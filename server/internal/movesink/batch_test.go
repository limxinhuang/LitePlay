package movesink

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"liteplay/server/internal/moveproto"
	"liteplay/server/internal/movetest"
)

// makeBatch 构造冻结清单并完成预检+登记。
func makeBatch(t testing.TB, s *Sink, deviceID, dirID string, names []string, datas [][]byte) (string, []byte, string) {
	t.Helper()
	batchID := randomID()
	m := moveproto.Manifest{Protocol: moveproto.Version, BatchID: batchID, VolumeID: s.VolumeID(), DirID: dirID, Files: []moveproto.ManifestFile{}}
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
	pf, err := s.Preflight(deviceID, dirID, m.Files, "copy")
	if err != nil {
		t.Fatalf("预检失败: %v", err)
	}
	if _, err := s.CreateBatch(deviceID, dirID, raw, digest, pf.PreflightID, "copy"); err != nil {
		t.Fatalf("登记失败: %v", err)
	}
	return batchID, raw, digest
}

func sendChunks(t testing.TB, s *Sink, deviceID, batchID, fileID string, data []byte, chunk int) {
	t.Helper()
	for off := 0; off < len(data); off += chunk {
		end := off + chunk
		if end > len(data) {
			end = len(data)
		}
		part := data[off:end]
		sum := sha256.Sum256(part)
		h := ChunkHeader{BatchID: batchID, FileID: fileID, Epoch: s.Epoch(),
			Offset: int64(off), Length: int64(len(part)), SHA256: hex.EncodeToString(sum[:])}
		res, err := s.Chunk(deviceID, h, bytes.NewReader(part))
		if err != nil {
			t.Fatalf("块 %d 失败: %v", off, err)
		}
		if res.DurableOffset != int64(end) {
			t.Fatalf("durable %d != %d", res.DurableOffset, end)
		}
	}
}

func waitOp(t testing.TB, s *Sink, batchID, kind string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var state string
		err := s.db.QueryRow(`SELECT state FROM move_ops WHERE batch_id=? AND kind=? ORDER BY created DESC LIMIT 1`, batchID, kind).Scan(&state)
		if err == nil && state != "running" {
			return state
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("任务超时")
	return ""
}

func sealAll(t testing.TB, s *Sink, deviceID, batchID string, m moveproto.Manifest) {
	t.Helper()
	for _, f := range m.Files {
		if _, err := s.Seal(deviceID, batchID, f.FileID, f.Size, f.SHA256); err != nil {
			t.Fatalf("seal 失败: %v", err)
		}
	}
}

func parseManifest(t testing.TB, raw []byte) moveproto.Manifest {
	t.Helper()
	m, err := moveproto.ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// C01/C03/C08/C09/C10 主链路：预检→登记→分块→收齐→回读→无覆盖发布→回执。
func TestCopyPipeline(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	datas := [][]byte{movetest.Bytes(1, 300000), movetest.Bytes(2, 700000)}
	names := []string{"甲.mkv", "乙.mp4"}
	batchID, raw, digest := makeBatch(t, s, d.ID, s.ScopeID(), names, datas)
	m := parseManifest(t, raw)
	for i, f := range m.Files {
		sendChunks(t, s, d.ID, batchID, f.FileID, datas[i], moveproto.DefaultChunk)
	}
	sealAll(t, s, d.ID, batchID, m)
	if st := waitOp(t, s, batchID, "verify"); st != "done" {
		t.Fatalf("回读 %s", st)
	}
	if _, err := s.Publish(d.ID, batchID, digest, 0); err != nil {
		t.Fatal(err)
	}
	if st := waitOp(t, s, batchID, "publish"); st != "done" {
		t.Fatalf("发布 %s", st)
	}
	st, err := s.Status(d.ID, batchID)
	if err != nil || st.State != moveproto.StateCommitted || st.Published != 2 {
		t.Fatalf("状态 %+v %v", st, err)
	}
	// 正式文件哈希正确；暂存已重命名；保护副本独立存在。
	for i, name := range names {
		got := movetest.MustHash(t, filepath.Join(tree.Target, name))
		if got != m.Files[i].SHA256 {
			t.Fatalf("正式文件哈希不符 %s", name)
		}
		if _, err := os.Lstat(filepath.Join(tree.Target, StagingName, "b", batchID, m.Files[i].FileID)); !os.IsNotExist(err) {
			t.Fatal("暂存未重命名")
		}
		p := filepath.Join(tree.Target, StagingName, "p", batchID, m.Files[i].FileID)
		if movetest.MustHash(t, p) != m.Files[i].SHA256 {
			t.Fatal("保护副本不符")
		}
	}
	// 回执逐项核对。
	challenge := strings.Repeat("ab", 16)
	rec, err := s.Receipt(d.ID, batchID, digest, challenge)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Challenge != challenge || rec.BatchID != batchID || rec.Digest != digest || len(rec.Files) != 2 || rec.Protection != "copy" {
		t.Fatalf("回执不符 %+v", rec)
	}
	for i, f := range rec.Files {
		if f.SHA256 != m.Files[i].SHA256 || f.FinalIdentity == "" {
			t.Fatal("回执文件记录不符")
		}
	}
	// 错误挑战与错误摘要拒绝。
	if _, err := s.Receipt(d.ID, batchID, digest, "zz"); err == nil {
		t.Fatal("非法挑战未拒绝")
	}
	if _, err := s.Receipt(d.ID, batchID, strings.Repeat("0", 64), challenge); err == nil {
		t.Fatal("错误摘要未拒绝")
	}
	tree.VerifyOutside(t)
}

// C04：重放不追加；非法块拒绝；正确断点不前移。
func TestChunkReplayRules(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	data := movetest.Bytes(7, 1000)
	batchID, raw, _ := makeBatch(t, s, d.ID, s.ScopeID(), []string{"片.mkv"}, [][]byte{data})
	m := parseManifest(t, raw)
	fid := m.Files[0].FileID
	put := func(off int64, part []byte, digest string) (ChunkResult, error) {
		if digest == "" {
			sum := sha256.Sum256(part)
			digest = hex.EncodeToString(sum[:])
		}
		return s.Chunk(d.ID, ChunkHeader{BatchID: batchID, FileID: fid, Epoch: s.Epoch(),
			Offset: off, Length: int64(len(part)), SHA256: digest}, bytes.NewReader(part))
	}
	if res, err := put(0, data[:600], ""); err != nil || res.DurableOffset != 600 || res.Replay {
		t.Fatalf("首块 %v %v", res, err)
	}
	// 完全相同的重放：返回原结果，不追加。
	if res, err := put(0, data[:600], ""); err != nil || !res.Replay || res.DurableOffset != 600 {
		t.Fatalf("重放 %v %v", res, err)
	}
	// 同偏移不同内容。
	if _, err := put(0, movetest.Bytes(8, 600), ""); !errors.Is(err, ErrOffset) {
		t.Fatalf("不同内容 %v", err)
	}
	// 同偏移不同长度。
	if _, err := put(0, data[:500], ""); !errors.Is(err, ErrOffset) {
		t.Fatalf("不同长度 %v", err)
	}
	// 部分重叠越过已确认边界。
	if _, err := put(300, data[300:900], ""); !errors.Is(err, ErrOffset) {
		t.Fatalf("部分重叠 %v", err)
	}
	// 跳写。
	if _, err := put(700, data[700:900], ""); !errors.Is(err, ErrOffset) {
		t.Fatalf("跳写 %v", err)
	}
	// 负偏移、零长、超长。
	if _, err := s.Chunk(d.ID, ChunkHeader{BatchID: batchID, FileID: fid, Epoch: s.Epoch(), Offset: -1, Length: 10, SHA256: strings.Repeat("0", 64)}, bytes.NewReader(nil)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("负偏移 %v", err)
	}
	if _, err := put(600, nil, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("零长 %v", err)
	}
	if _, err := put(600, make([]byte, moveproto.MaxChunk+1), ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("超长 %v", err)
	}
	// 错误块摘要：不推进。
	if _, err := put(600, data[600:900], strings.Repeat("1", 64)); !errors.Is(err, ErrHash) {
		t.Fatalf("错误摘要 %v", err)
	}
	st, _ := s.Status(d.ID, batchID)
	if st.Files[0].DurableOffset != 600 {
		t.Fatalf("断点前移 %d", st.Files[0].DurableOffset)
	}
	// 代次不符。
	if _, err := s.Chunk(d.ID, ChunkHeader{BatchID: batchID, FileID: fid, Epoch: "other", Offset: 600, Length: 400, SHA256: strings.Repeat("0", 64)}, bytes.NewReader(data[600:])); !errors.Is(err, ErrVolumeChanged) {
		t.Fatalf("代次 %v", err)
	}
	// 正确续传。
	if res, err := put(600, data[600:], ""); err != nil || res.DurableOffset != 1000 {
		t.Fatalf("续传 %v %v", res, err)
	}
	tree.VerifyOutside(t)
}

// C03：块大小前后 1 字节与整倍数。
func TestChunkBoundaries(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	c := moveproto.DefaultChunk
	sizes := []int64{int64(c - 1), int64(c), int64(c + 1), int64(2*c + 3)}
	names := []string{"a.mkv", "b.mkv", "c.mkv", "d.mkv"}
	datas := make([][]byte, len(sizes))
	for i, n := range sizes {
		datas[i] = movetest.Bytes(int64(i+1), n)
	}
	batchID, raw, digest := makeBatch(t, s, d.ID, s.ScopeID(), names, datas)
	m := parseManifest(t, raw)
	for i, f := range m.Files {
		sendChunks(t, s, d.ID, batchID, f.FileID, datas[i], c)
	}
	sealAll(t, s, d.ID, batchID, m)
	if st := waitOp(t, s, batchID, "verify"); st != "done" {
		t.Fatalf("回读 %s", st)
	}
	if _, err := s.Publish(d.ID, batchID, digest, 0); err != nil {
		t.Fatal(err)
	}
	if st := waitOp(t, s, batchID, "publish"); st != "done" {
		t.Fatalf("发布 %s", st)
	}
	for i, name := range names {
		if movetest.MustHash(t, filepath.Join(tree.Target, name)) != m.Files[i].SHA256 {
			t.Fatalf("哈希不符 %s", name)
		}
	}
	tree.VerifyOutside(t)
}

// C05/C10：写入后同步前、发布各阶段中断，重启对账，不产生第二份正式视频。
func TestCrashRecovery(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	data := movetest.Bytes(3, 1500)
	batchID, raw, digest := makeBatch(t, s, d.ID, s.ScopeID(), []string{"影.mkv"}, [][]byte{data})
	m := parseManifest(t, raw)
	fid := m.Files[0].FileID

	// 1) 写入后检查点前失败：durable 不推进；重启截断多余尾部。
	s.faultAfterWrite = func() error { return ErrSync }
	sum := sha256.Sum256(data[:600])
	_, err := s.Chunk(d.ID, ChunkHeader{BatchID: batchID, FileID: fid, Epoch: s.Epoch(), Offset: 0, Length: 600, SHA256: hex.EncodeToString(sum[:])}, bytes.NewReader(data[:600]))
	if !errors.Is(err, ErrSync) {
		t.Fatalf("注入失败 %v", err)
	}
	s.faultAfterWrite = nil
	st, _ := s.Status(d.ID, batchID)
	if st.Files[0].DurableOffset != 0 {
		t.Fatal("失败块推进了断点")
	}
	s.Close()
	s = openSink(t, tree, ".")
	li, err := os.Lstat(filepath.Join(tree.Target, StagingName, "b", batchID, fid))
	if err != nil || li.Size() != 0 {
		t.Fatalf("重启未回退暂存 %v %d", err, li.Size())
	}
	sendChunks(t, s, d.ID, batchID, fid, data, 512<<10)
	sealAll(t, s, d.ID, batchID, m)
	if st := waitOp(t, s, batchID, "verify"); st != "done" {
		t.Fatalf("回读 %s", st)
	}

	// 2) 重命名前中断：重启后仍可发布。
	s.faultBeforeRename = func() error { return ErrSync }
	if _, err := s.Publish(d.ID, batchID, digest, 0); err != nil {
		t.Fatal(err)
	}
	if st := waitOp(t, s, batchID, "publish"); st != "failed" {
		t.Fatalf("应失败 %s", st)
	}
	s.faultBeforeRename = nil
	s.Close()
	s = openSink(t, tree, ".")
	if _, err := s.Publish(d.ID, batchID, digest, 0); err != nil {
		t.Fatalf("重启后发布 %v", err)
	}
	if st := waitOp(t, s, batchID, "publish"); st != "done" {
		t.Fatalf("发布 %s", st)
	}
	if movetest.MustHash(t, filepath.Join(tree.Target, "影.mkv")) != m.Files[0].SHA256 {
		t.Fatal("哈希不符")
	}

	// 3) 重命名后、记账前中断：重启按意图与身份对账为已发布，不重复发布。
	batchID2, raw2, digest2 := makeBatch(t, s, d.ID, s.ScopeID(), []string{"续.mkv"}, [][]byte{movetest.Bytes(4, 900)})
	m2 := parseManifest(t, raw2)
	sendChunks(t, s, d.ID, batchID2, m2.Files[0].FileID, movetest.Bytes(4, 900), 512<<10)
	sealAll(t, s, d.ID, batchID2, m2)
	waitOp(t, s, batchID2, "verify")
	s.faultAfterRename = func() error { return ErrSync }
	if _, err := s.Publish(d.ID, batchID2, digest2, 0); err != nil {
		t.Fatal(err)
	}
	if st := waitOp(t, s, batchID2, "publish"); st != "failed" {
		t.Fatalf("应失败 %s", st)
	}
	s.faultAfterRename = nil
	s.Close()
	s = openSink(t, tree, ".")
	st2, err := s.Status(d.ID, batchID2)
	if err != nil {
		t.Fatal(err)
	}
	if st2.Files[0].State != moveproto.FilePublished {
		t.Fatalf("重启对账未识别已发布 %s", st2.Files[0].State)
	}
	if _, err := s.Publish(d.ID, batchID2, digest2, 0); err != nil {
		t.Fatal(err)
	}
	if st := waitOp(t, s, batchID2, "publish"); st != "done" {
		t.Fatalf("发布 %s", st)
	}
	// 正式目录只有一份。
	entries, _ := os.ReadDir(tree.Target)
	count := 0
	for _, e := range entries {
		if e.Name() == "续.mkv" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("重复正式文件 %d", count)
	}
	tree.VerifyOutside(t)
}

// C08：收齐后改 1 字节（长度不变），全文件回读拒绝，整批不发布。
func TestTamperReadback(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	data := movetest.Bytes(5, 2000)
	batchID, raw, digest := makeBatch(t, s, d.ID, s.ScopeID(), []string{"坏.mkv"}, [][]byte{data})
	m := parseManifest(t, raw)
	sendChunks(t, s, d.ID, batchID, m.Files[0].FileID, data, 512<<10)
	s.readDelay = 500 * time.Millisecond
	sealAll(t, s, d.ID, batchID, m)
	// 回读期间篡改暂存 1 字节。
	p := filepath.Join(tree.Target, StagingName, "b", batchID, m.Files[0].FileID)
	f, err := os.OpenFile(p, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	b := []byte{data[100] ^ 0xff}
	if _, err := f.WriteAt(b, 100); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if st := waitOp(t, s, batchID, "verify"); st != "failed" {
		t.Fatalf("篡改后应失败 %s", st)
	}
	st, _ := s.Status(d.ID, batchID)
	if st.State != moveproto.StateFailed || st.Files[0].State != moveproto.FileFailed {
		t.Fatalf("状态 %+v", st)
	}
	if _, err := s.Publish(d.ID, batchID, digest, 0); err == nil {
		t.Fatal("篡改后仍可发布")
	}
	if _, err := os.Lstat(filepath.Join(tree.Target, "坏.mkv")); !os.IsNotExist(err) {
		t.Fatal("篡改后仍发布")
	}
	tree.VerifyOutside(t)
}

// C09：发布前出现外来同名文件，不覆盖；记录已发布/冲突/未发布。
func TestNameConflictPublish(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	datas := [][]byte{movetest.Bytes(11, 500), movetest.Bytes(12, 500)}
	batchID, raw, digest := makeBatch(t, s, d.ID, s.ScopeID(), []string{"一.mkv", "二.mkv"}, datas)
	m := parseManifest(t, raw)
	for i, f := range m.Files {
		sendChunks(t, s, d.ID, batchID, f.FileID, datas[i], 512<<10)
	}
	sealAll(t, s, d.ID, batchID, m)
	waitOp(t, s, batchID, "verify")
	// 外来同名文件（不同内容）。
	foreign := movetest.Bytes(99, 77)
	if err := os.WriteFile(filepath.Join(tree.Target, "二.mkv"), foreign, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Publish(d.ID, batchID, digest, 0); err != nil {
		t.Fatal(err)
	}
	if st := waitOp(t, s, batchID, "publish"); st != "failed" {
		t.Fatalf("应失败 %s", st)
	}
	st, _ := s.Status(d.ID, batchID)
	if st.Published != 1 || st.Conflicts != 1 || st.State != moveproto.StateFailed {
		t.Fatalf("状态 %+v", st)
	}
	// 外来文件未被覆盖；第一个正式文件完好。
	if movetest.MustHash(t, filepath.Join(tree.Target, "二.mkv")) != movetest.Checksum(foreign) {
		t.Fatal("外来文件被覆盖")
	}
	if movetest.MustHash(t, filepath.Join(tree.Target, "一.mkv")) != m.Files[0].SHA256 {
		t.Fatal("已发布文件受损")
	}
	if _, err := s.Receipt(d.ID, batchID, digest, strings.Repeat("ab", 16)); err == nil {
		t.Fatal("冲突批次仍出回执")
	}
	tree.VerifyOutside(t)
}

// 额度账本：预留、按实际收到入账、重发计网络消耗、崩溃预留核销。
func TestQuotaLedger(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	s.SetPolicy(1500, 5, nil)
	data := movetest.Bytes(21, 1000)
	batchID, raw, _ := makeBatch(t, s, d.ID, s.ScopeID(), []string{"额.mkv"}, [][]byte{data})
	m := parseManifest(t, raw)
	fid := m.Files[0].FileID
	sendChunks(t, s, d.ID, batchID, fid, data[:600], 600)
	// 重放同样计入网络消耗。
	sum := sha256.Sum256(data[:600])
	if _, err := s.Chunk(d.ID, ChunkHeader{BatchID: batchID, FileID: fid, Epoch: s.Epoch(), Offset: 0, Length: 600, SHA256: hex.EncodeToString(sum[:])}, bytes.NewReader(data[:600])); err != nil {
		t.Fatal(err)
	}
	_, used, _, _ := s.QuotaOverview()
	if used != 1200 {
		t.Fatalf("用量 %d", used)
	}
	// 超出额度：拒收。
	if _, err := s.Chunk(d.ID, ChunkHeader{BatchID: batchID, FileID: fid, Epoch: s.Epoch(), Offset: 600, Length: 400, SHA256: movetest.Checksum(data[600:])}, bytes.NewReader(data[600:])); !errors.Is(err, ErrQuota) {
		t.Fatalf("超额 %v", err)
	}
	// 不限额后可继续。
	s.SetPolicy(0, 5, nil)
	rest := data[600:]
	if _, err := s.Chunk(d.ID, ChunkHeader{BatchID: batchID, FileID: fid, Epoch: s.Epoch(), Offset: 600, Length: int64(len(rest)), SHA256: movetest.Checksum(rest)}, bytes.NewReader(rest)); err != nil {
		t.Fatalf("续传 %v", err)
	}
	_, used, _, _ = s.QuotaOverview()
	if used != 1600 {
		t.Fatalf("用量 %d", used)
	}
	// 崩溃预留核销：手工制造未核销预留后重启。
	if _, err := s.db.Exec(`UPDATE move_quota SET reserved=reserved+250`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = openSink(t, tree, ".")
	_, used, reserved, _ := s.QuotaOverview()
	if used != 1850 || reserved != 0 {
		t.Fatalf("崩溃核销 used=%d reserved=%d", used, reserved)
	}
	tree.VerifyOutside(t)
}

// C12/C13：取消保留已发布与受控暂存；管理员清理只处理归属明确的半成品。
func TestCancelAndCleanup(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	datas := [][]byte{movetest.Bytes(31, 800), movetest.Bytes(32, 800)}
	batchID, raw, _ := makeBatch(t, s, d.ID, s.ScopeID(), []string{"留.mkv", "弃.mkv"}, datas)
	m := parseManifest(t, raw)
	sendChunks(t, s, d.ID, batchID, m.Files[0].FileID, datas[0], 512<<10)
	sendChunks(t, s, d.ID, batchID, m.Files[1].FileID, datas[1][:300], 300)
	// 自动清理也必须保留未登记文件。
	unknown := filepath.Join(tree.Target, StagingName, "b", batchID, "unknown-file")
	if err := os.WriteFile(unknown, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Cancel(d.ID, batchID, 0); err != nil {
		t.Fatal(err)
	}
	st, _ := s.Status(d.ID, batchID)
	if st.State != moveproto.StateCancelled {
		t.Fatalf("状态 %s", st.State)
	}
	// 取消后拒收新块。
	if _, err := s.Chunk(d.ID, ChunkHeader{BatchID: batchID, FileID: m.Files[1].FileID, Epoch: s.Epoch(), Offset: 300, Length: 500, SHA256: movetest.Checksum(datas[1][300:])}, bytes.NewReader(datas[1][300:])); err == nil {
		t.Fatal("取消后仍收块")
	}
	if _, err := os.Lstat(filepath.Join(tree.Target, StagingName, "b", batchID, m.Files[1].FileID)); !os.IsNotExist(err) {
		t.Fatal("取消时未立即清理")
	}
	if err := s.CleanupStaging(batchID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(tree.Target, StagingName, "b", batchID, m.Files[1].FileID)); !os.IsNotExist(err) {
		t.Fatal("暂存未清理")
	}
	if _, err := os.Lstat(unknown); err != nil {
		t.Fatal("未识别文件被删")
	}
	// 活跃批次禁止清理。
	batchID2, _, _ := makeBatch(t, s, d.ID, s.ScopeID(), []string{"活.mkv"}, [][]byte{movetest.Bytes(33, 100)})
	if err := s.CleanupStaging(batchID2); err == nil {
		t.Fatal("活跃批次被清理")
	}
	tree.VerifyOutside(t)
}

// C11：慢回读期间短请求仍可用，进度可查询，暂停/恢复有效。
func TestSlowVerifyStatus(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	data := movetest.Bytes(41, 3<<20)
	batchID, raw, _ := makeBatch(t, s, d.ID, s.ScopeID(), []string{"慢.mkv"}, [][]byte{data})
	m := parseManifest(t, raw)
	sendChunks(t, s, d.ID, batchID, m.Files[0].FileID, data, moveproto.DefaultChunk)
	s.readDelay = 40 * time.Millisecond
	sealAll(t, s, d.ID, batchID, m)
	// 回读期间状态查询必须快速返回。
	for i := 0; i < 3; i++ {
		start := time.Now()
		st, err := s.Status(d.ID, batchID)
		if err != nil || time.Since(start) > 100*time.Millisecond {
			t.Fatalf("状态查询阻塞 %v %v", err, time.Since(start))
		}
		if st.VerifyTotal != int64(len(data)) {
			t.Fatalf("校验总量 %d", st.VerifyTotal)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// 暂停后恢复仍能完成。
	if _, err := s.Pause(d.ID, batchID, 0); err != nil {
		t.Fatal(err)
	}
	waitOp(t, s, batchID, "verify")
	if _, err := s.Resume(d.ID, batchID, 0); err != nil {
		t.Fatal(err)
	}
	// Resume 不自动重启校验时用 Seal 重新触发（幂等）。
	sealAll(t, s, d.ID, batchID, m)
	if st := waitOp(t, s, batchID, "verify"); st != "done" {
		t.Fatalf("恢复后回读 %s", st)
	}
	s.readDelay = 0
	tree.VerifyOutside(t)
}

// C01：批量上限与危险样本在传输前拒绝。
func TestBatchLimits(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	names := make([]string, 100)
	datas := make([][]byte, 100)
	for i := range names {
		names[i] = "f" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + ".mkv"
		datas[i] = movetest.Bytes(int64(i), 16)
	}
	if _, _, digest := makeBatch(t, s, d.ID, s.ScopeID(), names, datas); digest == "" {
		t.Fatal("100 文件应合法")
	}
	// 101 个文件拒绝。
	names101 := append(append([]string{}, names...), "extra.mkv")
	datas101 := append(append([][]byte{}, datas...), movetest.Bytes(999, 16))
	m := moveproto.Manifest{Protocol: 1, BatchID: randomID(), VolumeID: s.VolumeID(), DirID: s.ScopeID()}
	for i := range names101 {
		m.Files = append(m.Files, moveproto.ManifestFile{FileID: randomID(), Name: names101[i], Size: 16, SHA256: movetest.Checksum(datas101[i]), Order: i})
	}
	if _, err := s.Preflight(d.ID, s.ScopeID(), m.Files, "copy"); err == nil {
		t.Fatal("101 文件未拒绝")
	}
	// 零字节、非视频、重名拒绝。
	if _, err := s.Preflight(d.ID, s.ScopeID(), []moveproto.ManifestFile{{Name: "z.mkv", Size: 0, Order: 0}}, "copy"); err == nil {
		t.Fatal("零字节未拒绝")
	}
	if _, err := s.Preflight(d.ID, s.ScopeID(), []moveproto.ManifestFile{{Name: "z.txt", Size: 10, Order: 0}}, "copy"); err == nil {
		t.Fatal("非视频未拒绝")
	}
	if _, err := s.Preflight(d.ID, s.ScopeID(), []moveproto.ManifestFile{{Name: "A.mkv", Size: 10, Order: 0}, {Name: "a.mkv", Size: 10, Order: 1}}, "copy"); err == nil {
		t.Fatal("批内重名未拒绝")
	}
	// 目标已有同名：预检报告冲突。
	if err := os.WriteFile(filepath.Join(tree.Target, "占.mkv"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	pf, err := s.Preflight(d.ID, s.ScopeID(), []moveproto.ManifestFile{{Name: "占.mkv", Size: 10, Order: 0}}, "copy")
	if !errors.Is(err, ErrNameConflict) || len(pf.Conflicts) != 1 {
		t.Fatalf("同名冲突 %v %+v", err, pf)
	}
	tree.VerifyOutside(t)
}

// 播放优先：活跃流期间拒收块，恢复后继续。
func TestPlaybackBusy(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	busy := false
	s.SetPolicy(0, 5, func() bool { return busy })
	data := movetest.Bytes(51, 400)
	batchID, raw, _ := makeBatch(t, s, d.ID, s.ScopeID(), []string{"播.mkv"}, [][]byte{data})
	m := parseManifest(t, raw)
	busy = true
	if _, err := s.Chunk(d.ID, ChunkHeader{BatchID: batchID, FileID: m.Files[0].FileID, Epoch: s.Epoch(), Offset: 0, Length: 400, SHA256: movetest.Checksum(data)}, bytes.NewReader(data)); !errors.Is(err, ErrPlayback) {
		t.Fatalf("播放优先 %v", err)
	}
	busy = false
	sendChunks(t, s, d.ID, batchID, m.Files[0].FileID, data, 400)
	tree.VerifyOutside(t)
}
