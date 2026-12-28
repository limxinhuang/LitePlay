package movesink

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"liteplay/server/internal/moveproto"
	"liteplay/server/internal/movetest"
)

// makeMoveBatch 构造 move 模式冻结清单并完成预检+登记。
func makeMoveBatch(t testing.TB, s *Sink, deviceID, dirID string, names []string, datas [][]byte) (string, []byte, string) {
	t.Helper()
	batchID := randomID()
	m := moveproto.Manifest{Protocol: 1, BatchID: batchID, VolumeID: s.VolumeID(), DirID: dirID, Files: []moveproto.ManifestFile{}}
	for i, data := range datas {
		m.Files = append(m.Files, moveproto.ManifestFile{
			FileID: randomID(), Name: names[i], Size: int64(len(data)),
			SHA256: movetest.Checksum(data), Order: i,
		})
	}
	raw, err := m.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	digest, err := m.Digest()
	if err != nil {
		t.Fatal(err)
	}
	pf, err := s.Preflight(deviceID, dirID, m.Files, "move")
	if err != nil {
		t.Fatalf("预检失败: %v", err)
	}
	if _, err := s.CreateBatch(deviceID, dirID, raw, digest, pf.PreflightID, "move"); err != nil {
		t.Fatalf("登记失败: %v", err)
	}
	return batchID, raw, digest
}

// commitMoveBatch 传输、回读、发布 move 批次至整批提交。
func commitMoveBatch(t testing.TB, s *Sink, deviceID, batchID string, raw []byte, datas [][]byte) moveproto.Manifest {
	t.Helper()
	m := parseManifest(t, raw)
	for i, f := range m.Files {
		sendChunks(t, s, deviceID, batchID, f.FileID, datas[i], moveproto.DefaultChunk)
	}
	sealAll(t, s, deviceID, batchID, m)
	if st := waitOp(t, s, batchID, "verify"); st != "done" {
		t.Fatalf("回读 %s", st)
	}
	digest, _ := m.Digest()
	if _, err := s.Publish(deviceID, batchID, digest, 0); err != nil {
		t.Fatal(err)
	}
	if st := waitOp(t, s, batchID, "publish"); st != "done" {
		t.Fatalf("发布 %s", st)
	}
	return m
}

func cleanupChallenge() string { return strings.Repeat("cd", 16) }

// waitCleanup 轮询直到许可就绪或失败。
func waitCleanup(t testing.TB, s *Sink, deviceID, batchID, receiptID, fileID, challenge, expected string) (moveproto.CleanupCheckResult, error) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		res, err := s.CleanupCheck(deviceID, batchID, receiptID, fileID, challenge, expected)
		if err != nil {
			return res, err
		}
		if res.State != moveproto.CleanupVerifying {
			return res, nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("清理核验超时")
	return moveproto.CleanupCheckResult{}, nil
}

// D01（接收侧）：仅复制批次永远拿不到清理许可；未提交批次同样拒绝。
func TestCleanupCheckCopyDenied(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	data := movetest.Bytes(21, 200000)
	batchID, raw, digest := makeBatch(t, s, d.ID, s.ScopeID(), []string{"仅复制.mkv"}, [][]byte{data})
	m := commitMoveBatch(t, s, d.ID, batchID, raw, [][]byte{data})
	rec, err := s.Receipt(d.ID, batchID, digest, cleanupChallenge())
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CleanupCheck(d.ID, batchID, rec.ReceiptID, m.Files[0].FileID, cleanupChallenge(), rec.Files[0].FinalIdentity)
	if !errors.Is(err, ErrState) {
		t.Fatalf("仅复制批次应拒绝清理许可: %v", err)
	}
	// move 批次未提交也拒绝。
	b2, raw2, _ := makeMoveBatch(t, s, d.ID, s.ScopeID(), []string{"未提交.mkv"}, [][]byte{movetest.Bytes(22, 1000)})
	m2 := parseManifest(t, raw2)
	if _, err := s.CleanupCheck(d.ID, b2, "any", m2.Files[0].FileID, cleanupChallenge(), "ident"); !errors.Is(err, ErrState) {
		t.Fatalf("未提交批次应拒绝: %v", err)
	}
	tree.VerifyOutside(t)
}

// 许可生命周期：核验中 → 就绪；同挑战幂等；许可绑定挑战与身份。
func TestCleanupPermitLifecycle(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	data := movetest.Bytes(23, 300000)
	batchID, raw, digest := makeMoveBatch(t, s, d.ID, s.ScopeID(), []string{"许可.mkv"}, [][]byte{data})
	m := commitMoveBatch(t, s, d.ID, batchID, raw, [][]byte{data})
	rec, err := s.Receipt(d.ID, batchID, digest, cleanupChallenge())
	if err != nil {
		t.Fatal(err)
	}
	fid, expected := m.Files[0].FileID, rec.Files[0].FinalIdentity
	res, err := waitCleanup(t, s, d.ID, batchID, rec.ReceiptID, fid, cleanupChallenge(), expected)
	if err != nil || res.State != moveproto.CleanupReady || res.Permit == nil {
		t.Fatalf("许可未就绪: %+v %v", res, err)
	}
	p := res.Permit
	if p.ActionID == "" || p.Challenge != cleanupChallenge() || p.TargetIdentity != expected || p.FileID != fid {
		t.Fatalf("许可绑定不符: %+v", p)
	}
	if p.Expires <= s.now().UnixMilli() || p.Expires > s.now().Add(PermitTTL).UnixMilli() {
		t.Fatalf("许可有效期不符: %+v", p)
	}
	// 同挑战幂等：同一动作编号。
	res2, err := s.CleanupCheck(d.ID, batchID, rec.ReceiptID, fid, cleanupChallenge(), expected)
	if err != nil || res2.State != moveproto.CleanupReady || res2.Permit.ActionID != p.ActionID {
		t.Fatalf("幂等返回不符: %+v %v", res2, err)
	}
	// 错误预期身份拒绝。
	if _, err := s.CleanupCheck(d.ID, batchID, rec.ReceiptID, fid, cleanupChallenge(), "wrong-identity"); !errors.Is(err, ErrState) {
		t.Fatalf("错误身份应拒绝: %v", err)
	}
	// 非法挑战与空参数拒绝。
	if _, err := s.CleanupCheck(d.ID, batchID, rec.ReceiptID, fid, "zz", expected); !errors.Is(err, ErrInvalid) {
		t.Fatalf("非法挑战应拒绝: %v", err)
	}
	if _, err := s.CleanupCheck(d.ID, batchID, "", fid, cleanupChallenge(), expected); !errors.Is(err, ErrInvalid) {
		t.Fatalf("空回执应拒绝: %v", err)
	}
	// 他人回执不可用。
	other, _ := enrollDevice(t, s, "另一台")
	if _, err := s.CleanupCheck(other.ID, batchID, rec.ReceiptID, fid, cleanupChallenge(), expected); !errors.Is(err, ErrNotFound) {
		t.Fatalf("越权批次应拒绝: %v", err)
	}
	tree.VerifyOutside(t)
}

// 许可过期：同挑战稳定报错；新挑战重新核验后签发新许可。
func TestCleanupPermitExpiry(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	data := movetest.Bytes(24, 150000)
	batchID, raw, digest := makeMoveBatch(t, s, d.ID, s.ScopeID(), []string{"过期.mkv"}, [][]byte{data})
	m := commitMoveBatch(t, s, d.ID, batchID, raw, [][]byte{data})
	rec, err := s.Receipt(d.ID, batchID, digest, cleanupChallenge())
	if err != nil {
		t.Fatal(err)
	}
	fid, expected := m.Files[0].FileID, rec.Files[0].FinalIdentity
	res, err := waitCleanup(t, s, d.ID, batchID, rec.ReceiptID, fid, cleanupChallenge(), expected)
	if err != nil || res.Permit == nil {
		t.Fatalf("许可未就绪: %v", err)
	}
	oldAction := res.Permit.ActionID
	// 时间推进超过许可有效期（回执仍在 10 分钟有效期内）。
	base := s.now()
	s.now = func() time.Time { return base.Add(PermitTTL + time.Second) }
	if _, err := s.CleanupCheck(d.ID, batchID, rec.ReceiptID, fid, cleanupChallenge(), expected); !errors.Is(err, ErrState) {
		t.Fatalf("过期许可同挑战应稳定报错: %v", err)
	}
	newChallenge := strings.Repeat("ef", 16)
	res2, err := waitCleanup(t, s, d.ID, batchID, rec.ReceiptID, fid, newChallenge, expected)
	if err != nil || res2.State != moveproto.CleanupReady || res2.Permit == nil {
		t.Fatalf("新挑战应重新核验: %+v %v", res2, err)
	}
	if res2.Permit.ActionID == oldAction || res2.Permit.Challenge != newChallenge {
		t.Fatalf("新许可绑定不符: %+v", res2.Permit)
	}
	tree.VerifyOutside(t)
}

// D07：许可发出后第二个写入者改写正式目标 → 许可作废、核验失败，
// 保护副本仍可恢复；同挑战稳定报错，新挑战也无法通过。
func TestCleanupTargetTamper(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	data := movetest.Bytes(25, 250000)
	batchID, raw, digest := makeMoveBatch(t, s, d.ID, s.ScopeID(), []string{"改写.mkv"}, [][]byte{data})
	m := commitMoveBatch(t, s, d.ID, batchID, raw, [][]byte{data})
	rec, err := s.Receipt(d.ID, batchID, digest, cleanupChallenge())
	if err != nil {
		t.Fatal(err)
	}
	fid, expected := m.Files[0].FileID, rec.Files[0].FinalIdentity
	res, err := waitCleanup(t, s, d.ID, batchID, rec.ReceiptID, fid, cleanupChallenge(), expected)
	if err != nil || res.Permit == nil {
		t.Fatalf("许可未就绪: %v", err)
	}
	// 模拟第二个 SMB 客户端覆盖正式文件（同长度不同内容）。
	target := filepath.Join(tree.Target, "改写.mkv")
	if err := os.WriteFile(target, movetest.Bytes(26, int64(len(data))), 0600); err != nil {
		t.Fatal(err)
	}
	// 同挑战：许可作废并重新核验，核验因内容变化失败。
	if _, err := s.CleanupCheck(d.ID, batchID, rec.ReceiptID, fid, cleanupChallenge(), expected); err != nil && !errors.Is(err, ErrState) {
		t.Fatalf("意外错误: %v", err)
	}
	if st := waitOp(t, s, batchID, "cleanup/"+fid); st != "failed" {
		t.Fatalf("改写后核验应失败: %s", st)
	}
	if _, err := s.CleanupCheck(d.ID, batchID, rec.ReceiptID, fid, cleanupChallenge(), expected); !errors.Is(err, ErrState) {
		t.Fatalf("失败后同挑战应稳定报错: %v", err)
	}
	// 新挑战重试仍失败。
	if _, err := waitCleanup(t, s, d.ID, batchID, rec.ReceiptID, fid, strings.Repeat("12", 16), expected); err == nil {
		t.Fatal("改写后新挑战不应取得许可")
	}
	// 保护副本完好，可恢复。
	protect := filepath.Join(tree.Target, StagingName, "p", batchID, fid)
	if movetest.MustHash(t, protect) != m.Files[0].SHA256 {
		t.Fatal("保护副本被改动")
	}
	tree.VerifyOutside(t)
}

// D08：撤销后不再签发新许可，但已发生动作仍可对账。
func TestCleanupRevokedReconcile(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	data := movetest.Bytes(27, 120000)
	batchID, raw, digest := makeMoveBatch(t, s, d.ID, s.ScopeID(), []string{"撤销.mkv"}, [][]byte{data})
	m := commitMoveBatch(t, s, d.ID, batchID, raw, [][]byte{data})
	rec, err := s.Receipt(d.ID, batchID, digest, cleanupChallenge())
	if err != nil {
		t.Fatal(err)
	}
	fid, expected := m.Files[0].FileID, rec.Files[0].FinalIdentity
	res, err := waitCleanup(t, s, d.ID, batchID, rec.ReceiptID, fid, cleanupChallenge(), expected)
	if err != nil || res.Permit == nil {
		t.Fatalf("许可未就绪: %v", err)
	}
	action := res.Permit.ActionID
	if err := s.RevokeDevice(d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CleanupCheck(d.ID, batchID, rec.ReceiptID, fid, strings.Repeat("34", 16), expected); err == nil {
		t.Fatal("撤销后不应签发许可")
	}
	// 撤销后仍允许对账已发生的动作。
	sum, err := s.CleanupResult(d.ID, batchID, fid, action, moveproto.CleanupDeleted)
	if err != nil || sum.Deleted != 1 || !sum.Complete {
		t.Fatalf("撤销后对账失败: %+v %v", sum, err)
	}
	tree.VerifyOutside(t)
}

// 清理结果对账规则：动作绑定、幂等、异结果拒绝、计数。
func TestCleanupResultRules(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	datas := [][]byte{movetest.Bytes(28, 100000), movetest.Bytes(29, 100000)}
	batchID, raw, digest := makeMoveBatch(t, s, d.ID, s.ScopeID(), []string{"甲.mkv", "乙.mkv"}, datas)
	m := commitMoveBatch(t, s, d.ID, batchID, raw, datas)
	rec, err := s.Receipt(d.ID, batchID, digest, cleanupChallenge())
	if err != nil {
		t.Fatal(err)
	}
	var actions [2]string
	for i, f := range m.Files {
		res, err := waitCleanup(t, s, d.ID, batchID, rec.ReceiptID, f.FileID, cleanupChallenge(), rec.Files[i].FinalIdentity)
		if err != nil || res.Permit == nil {
			t.Fatalf("许可未就绪: %v", err)
		}
		actions[i] = res.Permit.ActionID
	}
	// 错误动作编号拒绝。
	if _, err := s.CleanupResult(d.ID, batchID, m.Files[0].FileID, "wrong-action", moveproto.CleanupDeleted); !errors.Is(err, ErrState) {
		t.Fatalf("错误动作应拒绝: %v", err)
	}
	// 非法结果拒绝。
	if _, err := s.CleanupResult(d.ID, batchID, m.Files[0].FileID, actions[0], "bogus"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("非法结果应拒绝: %v", err)
	}
	sum, err := s.CleanupResult(d.ID, batchID, m.Files[0].FileID, actions[0], moveproto.CleanupDeleted)
	if err != nil || sum.Deleted != 1 || sum.Retained != 1 || sum.Complete {
		t.Fatalf("计数不符: %+v %v", sum, err)
	}
	// 同结果幂等。
	sum2, err := s.CleanupResult(d.ID, batchID, m.Files[0].FileID, actions[0], moveproto.CleanupDeleted)
	if err != nil || sum2.Deleted != 1 {
		t.Fatalf("幂等对账失败: %+v %v", sum2, err)
	}
	// 异结果拒绝（终态不可被旧请求覆盖）。
	if _, err := s.CleanupResult(d.ID, batchID, m.Files[0].FileID, actions[0], moveproto.CleanupFailed); !errors.Is(err, ErrState) {
		t.Fatalf("异结果应拒绝: %v", err)
	}
	// D17（接收侧）：已对账文件不再签发新许可。
	if _, err := s.CleanupCheck(d.ID, batchID, rec.ReceiptID, m.Files[0].FileID, strings.Repeat("56", 16), rec.Files[0].FinalIdentity); !errors.Is(err, ErrState) {
		t.Fatalf("已对账不应再签发: %v", err)
	}
	// 第二个文件失败 → 保留计数。
	sum3, err := s.CleanupResult(d.ID, batchID, m.Files[1].FileID, actions[1], moveproto.CleanupFailed)
	if err != nil || sum3.Deleted != 1 || sum3.Retained != 1 {
		t.Fatalf("失败计数不符: %+v %v", sum3, err)
	}
	tree.VerifyOutside(t)
}

// 保护副本释放：保留期内不释放；期满再验无误后逐份释放；绝不递归。
func TestReleaseProtectLifecycle(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	data := movetest.Bytes(30, 180000)
	batchID, raw, digest := makeMoveBatch(t, s, d.ID, s.ScopeID(), []string{"释放.mkv"}, [][]byte{data})
	m := commitMoveBatch(t, s, d.ID, batchID, raw, [][]byte{data})
	rec, err := s.Receipt(d.ID, batchID, digest, cleanupChallenge())
	if err != nil {
		t.Fatal(err)
	}
	fid := m.Files[0].FileID
	res, err := waitCleanup(t, s, d.ID, batchID, rec.ReceiptID, fid, cleanupChallenge(), rec.Files[0].FinalIdentity)
	if err != nil || res.Permit == nil {
		t.Fatalf("许可未就绪: %v", err)
	}
	if _, err := s.CleanupResult(d.ID, batchID, fid, res.Permit.ActionID, moveproto.CleanupDeleted); err != nil {
		t.Fatal(err)
	}
	protect := filepath.Join(tree.Target, StagingName, "p", batchID, fid)
	// 保留期内不释放。
	n, err := s.ReleaseProtect(batchID)
	if err != nil || n != 0 {
		t.Fatalf("保留期内不应释放: %d %v", n, err)
	}
	if _, err := os.Lstat(protect); err != nil {
		t.Fatal("保护副本提前消失")
	}
	// 推进时间超过保留期。
	base := s.now()
	s.now = func() time.Time { return base.Add(DefaultProtectRetention + time.Minute) }
	n, err = s.ReleaseProtect(batchID)
	if err != nil || n != 1 {
		t.Fatalf("期满应释放: %d %v", n, err)
	}
	if _, err := os.Lstat(protect); !os.IsNotExist(err) {
		t.Fatal("保护副本未释放")
	}
	// 正式文件仍在且内容正确；幂等。
	if movetest.MustHash(t, filepath.Join(tree.Target, "释放.mkv")) != m.Files[0].SHA256 {
		t.Fatal("正式文件被改动")
	}
	n, err = s.ReleaseProtect(batchID)
	if err != nil || n != 0 {
		t.Fatalf("重复释放应幂等: %d %v", n, err)
	}
	tree.VerifyOutside(t)
}

// 保护副本释放前正式文件被改写 → 不释放。
func TestReleaseProtectTampered(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	data := movetest.Bytes(31, 160000)
	batchID, raw, digest := makeMoveBatch(t, s, d.ID, s.ScopeID(), []string{"篡改.mkv"}, [][]byte{data})
	m := commitMoveBatch(t, s, d.ID, batchID, raw, [][]byte{data})
	rec, err := s.Receipt(d.ID, batchID, digest, cleanupChallenge())
	if err != nil {
		t.Fatal(err)
	}
	fid := m.Files[0].FileID
	res, err := waitCleanup(t, s, d.ID, batchID, rec.ReceiptID, fid, cleanupChallenge(), rec.Files[0].FinalIdentity)
	if err != nil || res.Permit == nil {
		t.Fatalf("许可未就绪: %v", err)
	}
	if _, err := s.CleanupResult(d.ID, batchID, fid, res.Permit.ActionID, moveproto.CleanupDeleted); err != nil {
		t.Fatal(err)
	}
	base := s.now()
	s.now = func() time.Time { return base.Add(DefaultProtectRetention + time.Minute) }
	// 正式文件被改写：身份与内容都不再匹配。
	if err := os.WriteFile(filepath.Join(tree.Target, "篡改.mkv"), movetest.Bytes(32, int64(len(data))), 0600); err != nil {
		t.Fatal(err)
	}
	n, err := s.ReleaseProtect(batchID)
	if err != nil || n != 0 {
		t.Fatalf("正式文件被改写不应释放: %d %v", n, err)
	}
	protect := filepath.Join(tree.Target, StagingName, "p", batchID, fid)
	if movetest.MustHash(t, protect) != m.Files[0].SHA256 {
		t.Fatal("保护副本应保留用于恢复")
	}
	tree.VerifyOutside(t)
}

// 失败项重试：failed 对账后新挑战可重新核验并签发新许可；
// 已清理（deleted）项永不重发。
func TestCleanupFailedRetry(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	data := movetest.Bytes(33, 140000)
	batchID, raw, digest := makeMoveBatch(t, s, d.ID, s.ScopeID(), []string{"重试.mkv"}, [][]byte{data})
	m := commitMoveBatch(t, s, d.ID, batchID, raw, [][]byte{data})
	rec, err := s.Receipt(d.ID, batchID, digest, cleanupChallenge())
	if err != nil {
		t.Fatal(err)
	}
	fid, expected := m.Files[0].FileID, rec.Files[0].FinalIdentity
	res, err := waitCleanup(t, s, d.ID, batchID, rec.ReceiptID, fid, cleanupChallenge(), expected)
	if err != nil || res.Permit == nil {
		t.Fatalf("许可未就绪: %v", err)
	}
	oldAction := res.Permit.ActionID
	if _, err := s.CleanupResult(d.ID, batchID, fid, oldAction, moveproto.CleanupFailed); err != nil {
		t.Fatal(err)
	}
	// 同挑战稳定报错。
	if _, err := s.CleanupCheck(d.ID, batchID, rec.ReceiptID, fid, cleanupChallenge(), expected); !errors.Is(err, ErrState) {
		t.Fatalf("失败后同挑战应稳定报错: %v", err)
	}
	// 新挑战重新核验 → 新许可。
	newChallenge := strings.Repeat("78", 16)
	res2, err := waitCleanup(t, s, d.ID, batchID, rec.ReceiptID, fid, newChallenge, expected)
	if err != nil || res2.State != moveproto.CleanupReady || res2.Permit == nil {
		t.Fatalf("失败项重试应取得新许可: %+v %v", res2, err)
	}
	if res2.Permit.ActionID == oldAction {
		t.Fatal("重试应签发新动作编号")
	}
	sum, err := s.CleanupResult(d.ID, batchID, fid, res2.Permit.ActionID, moveproto.CleanupDeleted)
	if err != nil || !sum.Complete {
		t.Fatalf("重试后对账失败: %+v %v", sum, err)
	}
	// 已清理后不再签发。
	if _, err := s.CleanupCheck(d.ID, batchID, rec.ReceiptID, fid, strings.Repeat("9a", 16), expected); !errors.Is(err, ErrState) {
		t.Fatalf("已清理不应再签发: %v", err)
	}
	tree.VerifyOutside(t)
}

// D04（接收侧）：同批同摘要同模式重放幂等；更换模式必须新建批次。
func TestBatchModeReplay(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	data := movetest.Bytes(34, 50000)
	_, raw, digest := makeMoveBatch(t, s, d.ID, s.ScopeID(), []string{"模式.mkv"}, [][]byte{data})
	m := parseManifest(t, raw)
	pf, err := s.Preflight(d.ID, s.ScopeID(), m.Files, "move")
	if err != nil {
		t.Fatal(err)
	}
	// 同模式重放幂等。
	if _, err := s.CreateBatch(d.ID, s.ScopeID(), raw, digest, pf.PreflightID, "move"); err != nil {
		t.Fatalf("同模式重放应幂等: %v", err)
	}
	// 改为仅复制：旧授权不覆盖新模式。
	if _, err := s.CreateBatch(d.ID, s.ScopeID(), raw, digest, pf.PreflightID, "copy"); !errors.Is(err, ErrManifest) {
		t.Fatalf("换模式应拒绝: %v", err)
	}
	tree.VerifyOutside(t)
}

// D18（接收侧）：只读目标 CanMove=false，搬移预检拒绝。
func TestCleanupReadOnlySink(t *testing.T) {
	tree := movetest.NewTree(t)
	s, err := Open(Config{Root: tree.Target, DataDir: tree.Data,
		VolumeID: "volume-test00000000000000000001", Writable: false})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	d, _ := enrollDevice(t, s, "电脑")
	caps, err := s.Capabilities(d.ID)
	if err != nil || caps.CanMove || caps.CanCopy {
		t.Fatalf("只读目标能力不符: %+v %v", caps, err)
	}
	files := []moveproto.ManifestFile{{FileID: randomID(), Name: "只读.mkv", Size: 10, SHA256: movetest.Checksum([]byte("0123456789")), Order: 0}}
	if _, err := s.Preflight(d.ID, s.ScopeID(), files, "move"); err == nil {
		t.Fatal("只读目标搬移预检应拒绝")
	}
	tree.VerifyOutside(t)
}

func TestCommittedRestartReceipt(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	data := movetest.Bytes(88, 32768)
	batch, raw, digest := makeMoveBatch(t, s, d.ID, s.ScopeID(), []string{"恢复.mkv"}, [][]byte{data})
	manifest := commitMoveBatch(t, s, d.ID, batch, raw, [][]byte{data})
	epoch := s.Epoch()
	s.Close()
	s = openSink(t, tree, ".")
	if _, err := s.ListDirs(d.ID, manifest.DirID, "", 10); err == nil {
		t.Fatal("旧引用不可枚举")
	}
	rec, err := s.Receipt(d.ID, batch, digest, cleanupChallenge())
	if err != nil || rec.Epoch == epoch || rec.DirID != manifest.DirID {
		t.Fatal("新回执未绑定原始目标", err)
	}
	res, err := waitCleanup(t, s, d.ID, batch, rec.ReceiptID, manifest.Files[0].FileID, cleanupChallenge(), rec.Files[0].FinalIdentity)
	if err != nil || res.Permit == nil {
		t.Fatal("重新核验失败", err)
	}
}
