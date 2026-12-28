//go:build windows

package movesource

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"liteplay/server/internal/moveproto"
	"liteplay/server/internal/movetest"
)

// 引擎侧删除闸门验收（D01-D17）。真实 Windows 文件操作＋协议假端＋
// 故障注入；只使用临时目录与合成数据。非 Windows 平台跳过。

func requireWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("搬移清理仅支持 Windows")
	}
}

// cleanupFake 是清理测试用接收端：可注入回执异常、许可拒绝、
// 响应丢失与许可绑定错误，并记录清理许可查询与对账调用。
type cleanupFake struct {
	mu           sync.Mutex
	state        string
	files        []moveproto.ReceiptFile
	volume       string
	epoch        string
	receiptFault string // missing/extra/dup/volume/challenge/expired
	permitMode   string // ready/deny/down
	permitFault  string // challenge/identity/expired
	resultDown   bool
	statusDown   bool
	canMove      bool
	checks       map[string]int    // fileID -> cleanup-check 次数
	results      map[string]string // fileID -> 最近结果
	resultCalls  int
}

func newCleanupFake() *cleanupFake {
	return &cleanupFake{
		state: moveproto.StateCommitted, volume: "volume-fake000000000000000001",
		epoch: "epoch-fake00000000000000000001", permitMode: "ready", canMove: true,
		checks: map[string]int{}, results: map[string]string{},
	}
}

func (f *cleanupFake) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var q map[string]any
		_ = json.Unmarshal(body, &q)
		f.mu.Lock()
		defer f.mu.Unlock()
		hijack := func() {
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					conn.Close()
					return
				}
			}
			t.Error("无法模拟响应丢失")
		}
		switch r.URL.Path {
		case "/move/v1/capabilities":
			json.NewEncoder(w).Encode(map[string]any{"code": "OK", "capabilities": moveproto.Capabilities{
				VolumeAlias: "假端盘", VolumeID: f.volume, MountEpoch: f.epoch,
				RootDirID: "dir-root-fake", ScopeID: "dir-root-fake",
				Writable: true, CanCopy: true, CanMove: f.canMove,
				Limits: moveproto.Limits{ChunkBytes: moveproto.MaxChunk, MinChunkBytes: moveproto.MinChunk},
			}})
		case "/move/v1/status":
			if f.statusDown {
				hijack()
				return
			}
			files := make([]moveproto.FileStatus, 0, len(f.files))
			for _, rf := range f.files {
				files = append(files, moveproto.FileStatus{FileID: rf.FileID, Name: rf.Name, Size: rf.Size,
					SHA256: rf.SHA256, DurableOffset: rf.Size, State: moveproto.FilePublished, FinalIdentity: rf.FinalIdentity})
			}
			json.NewEncoder(w).Encode(map[string]any{"code": "OK", "status": moveproto.BatchStatus{
				BatchID: q["batchId"].(string), State: f.state, Revision: 1, Mode: "move",
				Files: files, Published: len(files),
			}})
		case "/move/v1/receipt":
			challenge, _ := q["challenge"].(string)
			rec := moveproto.Receipt{
				Protocol: moveproto.Version, ReceiptID: "receipt-fake", Challenge: challenge,
				Instance: "instance-fake", Generation: 1, BatchID: q["batchId"].(string),
				Digest: q["digest"].(string), VolumeID: f.volume, Epoch: f.epoch,
				DirID: "dir-root-fake", CommitVersion: 1, Protection: "copy",
				Expires: time.Now().Add(10 * time.Minute).UnixMilli(), Files: append([]moveproto.ReceiptFile{}, f.files...),
			}
			switch f.receiptFault {
			case "missing":
				rec.Files = rec.Files[:len(rec.Files)-1]
			case "extra":
				rec.Files = append(rec.Files, moveproto.ReceiptFile{FileID: "extra", Name: "多.mkv", Size: 1, SHA256: "x", FinalIdentity: "y"})
			case "dup":
				rec.Files = append(rec.Files, rec.Files[0])
			case "volume":
				rec.VolumeID = "volume-other"
			case "challenge":
				rec.Challenge = "0000000000000000000000000000ffff"
			case "expired":
				rec.Expires = time.Now().Add(-time.Minute).UnixMilli()
			}
			json.NewEncoder(w).Encode(map[string]any{"code": "OK", "receipt": rec})
		case "/move/v1/cleanup-check":
			fileID, _ := q["fileId"].(string)
			challenge, _ := q["challenge"].(string)
			f.checks[fileID]++
			if f.permitMode == "down" {
				hijack()
				return
			}
			if f.permitMode == "deny" {
				w.WriteHeader(403)
				json.NewEncoder(w).Encode(moveproto.Fail("x", moveproto.Revoked, 0))
				return
			}
			var target string
			for _, rf := range f.files {
				if rf.FileID == fileID {
					target = rf.FinalIdentity
				}
			}
			permit := moveproto.CleanupPermit{ActionID: "action-" + fileID, FileID: fileID,
				Challenge: challenge, TargetIdentity: target, Expires: time.Now().Add(2 * time.Minute).UnixMilli()}
			switch f.permitFault {
			case "challenge":
				permit.Challenge = "0000000000000000000000000000ffff"
			case "identity":
				permit.TargetIdentity = "wrong-identity"
			case "expired":
				permit.Expires = time.Now().Add(-time.Minute).UnixMilli()
			}
			json.NewEncoder(w).Encode(map[string]any{"code": "OK",
				"cleanup": moveproto.CleanupCheckResult{State: moveproto.CleanupReady, Permit: &permit}})
		case "/move/v1/cleanup-result":
			if f.resultDown {
				hijack()
				return
			}
			fileID, _ := q["fileId"].(string)
			result, _ := q["result"].(string)
			f.results[fileID] = result
			f.resultCalls++
			deleted := 0
			for _, v := range f.results {
				if v == moveproto.CleanupDeleted {
					deleted++
				}
			}
			json.NewEncoder(w).Encode(map[string]any{"code": "OK", "cleanup": moveproto.CleanupSummary{
				Deleted: deleted, Retained: len(f.files) - deleted, Complete: deleted == len(f.files),
			}})
		default:
			w.WriteHeader(404)
			json.NewEncoder(w).Encode(moveproto.Fail("x", moveproto.Invalid, 0))
		}
	})
}

// newCleanupEngine 构造注入假端的引擎，并写入测试凭据。
func newCleanupEngine(t *testing.T, f *cleanupFake) *Engine {
	t.Helper()
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	e, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.Client = srv.Client()
	e.Base = srv.URL
	der := testCert(t)
	raw, _ := makeBinding(t, der, time.Now())
	if _, err := e.ImportBinding(raw); err != nil {
		t.Fatal(err)
	}
	protected, err := e.Protect([]byte("test-token"))
	if err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(e.path("token.bin"), protected); err != nil {
		t.Fatal(err)
	}
	return e
}

// makeMoveTask 创建合成源文件并冻结搬移清单，同步假端文件集合。
func makeMoveTask(t *testing.T, e *Engine, f *cleanupFake, dir string, seeds []int64, size int64) *Task {
	t.Helper()
	var paths []string
	for i, seed := range seeds {
		p := filepath.Join(dir, string(rune('A'+i))+"片.mkv")
		movetest.WriteFile(t, p, seed, size)
		paths = append(paths, p)
	}
	task, err := e.PrepareMove(paths, "dir-root-fake")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.SaveTask(task); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.files = nil
	for _, sf := range task.Files {
		f.files = append(f.files, moveproto.ReceiptFile{FileID: sf.FileID, Name: sf.Name, Size: sf.Size,
			SHA256: sf.SHA256, FinalIdentity: "final-" + sf.FileID})
	}
	f.mu.Unlock()
	return task
}

func runCleanupOpts() RunOptions {
	return RunOptions{PollEvery: 5 * time.Millisecond, BackoffBase: 5 * time.Millisecond}
}

func assertAllPresent(t *testing.T, task *Task) {
	t.Helper()
	for _, f := range task.Files {
		if got := movetest.MustHash(t, f.Path); got != f.SHA256 {
			t.Fatalf("源文件被改动或丢失: %s", f.Name)
		}
	}
}

// D01：仅复制任务绝不转入清理。
func TestCleanupCopyNeverDeletes(t *testing.T) {
	requireWindows(t)
	f := newCleanupFake()
	e := newCleanupEngine(t, f)
	p := filepath.Join(t.TempDir(), "仅复制.mkv")
	movetest.WriteFile(t, p, 40, 50000)
	task, err := e.Prepare([]string{p}, "dir-root-fake")
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.RunCleanup(context.Background(), task, runCleanupOpts())
	var pe *Error
	if !errors.As(err, &pe) || pe.Code != moveproto.Denied {
		t.Fatalf("仅复制应拒绝清理: %v", err)
	}
	if movetest.MustHash(t, p) != task.Files[0].SHA256 {
		t.Fatal("源文件被改动")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.checks) != 0 {
		t.Fatal("仅复制不应查询清理许可")
	}
}

// D17：整批成功后重启两端再请求完成状态——恰好删除指定原件，
// 父目录与其他文件仍在，历史动作没有第二次执行。
func TestCleanupMoveHappyPathIdempotent(t *testing.T) {
	requireWindows(t)
	f := newCleanupFake()
	e := newCleanupEngine(t, f)
	dir := t.TempDir()
	other := filepath.Join(dir, "无关.mkv")
	movetest.WriteFile(t, other, 99, 1000)
	task := makeMoveTask(t, e, f, dir, []int64{41, 42, 43}, 80000)
	rep, err := e.RunCleanup(context.Background(), task, runCleanupOpts())
	if err != nil || rep.State != batchDone || rep.Deleted != 3 || rep.Retained != 0 || rep.Unknown != 0 {
		t.Fatalf("清理报告不符: %+v %v", rep, err)
	}
	for _, sf := range task.Files {
		if _, err := os.Lstat(sf.Path); !os.IsNotExist(err) {
			t.Fatalf("源文件未删除: %s", sf.Name)
		}
	}
	// 父目录与无关文件仍在。
	if movetest.MustHash(t, other) != movetest.Checksum(movetest.Bytes(99, 1000)) {
		t.Fatal("无关文件被改动")
	}
	f.mu.Lock()
	checks, calls := len(f.checks), f.resultCalls
	f.mu.Unlock()
	if checks != 3 || calls != 3 {
		t.Fatalf("许可/对账次数不符: %d %d", checks, calls)
	}
	// 新引擎实例（模拟重启）再次请求：幂等，无新动作。
	e2, err := New(e.Dir)
	if err != nil {
		t.Fatal(err)
	}
	e2.Client, e2.Base = e.Client, e.Base
	task2, err := e2.LoadTask(task.BatchID)
	if err != nil {
		t.Fatal(err)
	}
	rep2, err := e2.RunCleanup(context.Background(), task2, runCleanupOpts())
	if err != nil || rep2.State != batchDone || rep2.Deleted != 3 {
		t.Fatalf("重启后幂等失败: %+v %v", rep2, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.checks) != checks || f.resultCalls != calls {
		t.Fatal("重启后重复执行了历史动作")
	}
}

// D02：传输/校验未完成时任何观察点都不删除。
func TestCleanupBeforeCommitted(t *testing.T) {
	requireWindows(t)
	for _, state := range []string{moveproto.StateTransferring, moveproto.StateVerifying, moveproto.StatePublishing, moveproto.StatePaused} {
		f := newCleanupFake()
		f.state = state
		e := newCleanupEngine(t, f)
		task := makeMoveTask(t, e, f, t.TempDir(), []int64{44, 45}, 40000)
		_, err := e.RunCleanup(context.Background(), task, runCleanupOpts())
		if err == nil {
			t.Fatalf("状态 %s 不应开始清理", state)
		}
		assertAllPresent(t, task)
	}
}

// D03：最后一个文件校验失败 → 整批 0 删除。
func TestCleanupVerifyFailed(t *testing.T) {
	requireWindows(t)
	for _, state := range []string{moveproto.StateFailed, moveproto.StateReview} {
		f := newCleanupFake()
		f.state = state
		e := newCleanupEngine(t, f)
		task := makeMoveTask(t, e, f, t.TempDir(), []int64{46, 47, 48}, 30000)
		_, err := e.RunCleanup(context.Background(), task, runCleanupOpts())
		if err == nil {
			t.Fatalf("状态 %s 不应开始清理", state)
		}
		assertAllPresent(t, task)
		f.mu.Lock()
		if len(f.checks) != 0 {
			f.mu.Unlock()
			t.Fatal("失败批次不应查询许可")
		}
		f.mu.Unlock()
	}
}

// D05：回执异常（缺项/多项/重复/错卷/错挑战/过期）均无法开启清理。
func TestCleanupReceiptAnomalies(t *testing.T) {
	requireWindows(t)
	for _, fault := range []string{"missing", "extra", "dup", "volume", "challenge", "expired"} {
		f := newCleanupFake()
		f.receiptFault = fault
		e := newCleanupEngine(t, f)
		task := makeMoveTask(t, e, f, t.TempDir(), []int64{49, 50}, 25000)
		_, err := e.RunCleanup(context.Background(), task, runCleanupOpts())
		if err == nil {
			t.Fatalf("回执异常 %s 未拒绝", fault)
		}
		assertAllPresent(t, task)
		f.mu.Lock()
		if len(f.checks) != 0 {
			f.mu.Unlock()
			t.Fatalf("回执异常 %s 不应查询许可", fault)
		}
		f.mu.Unlock()
	}
}

// D06：提交响应丢失后先查原任务；失联时保留源文件，不盲目删除。
func TestCleanupStatusFirst(t *testing.T) {
	requireWindows(t)
	f := newCleanupFake()
	e := newCleanupEngine(t, f)
	task := makeMoveTask(t, e, f, t.TempDir(), []int64{51}, 20000)
	// 状态查询失联：不删除。
	f.mu.Lock()
	f.statusDown = true
	f.mu.Unlock()
	_, err := e.RunCleanup(context.Background(), task, runCleanupOpts())
	var pe *Error
	if !errors.As(err, &pe) || pe.Code != moveproto.Retryable {
		t.Fatalf("失联应先查状态并可重试: %v", err)
	}
	assertAllPresent(t, task)
	// 恢复后先查状态再清理。
	f.mu.Lock()
	f.statusDown = false
	f.mu.Unlock()
	rep, err := e.RunCleanup(context.Background(), task, runCleanupOpts())
	if err != nil || rep.Deleted != 1 {
		t.Fatalf("恢复后清理失败: %+v %v", rep, err)
	}
}

// D08：许可被拒（撤销/换盘）→ 后续文件不再清理，源保留。
func TestCleanupPermitDenied(t *testing.T) {
	requireWindows(t)
	f := newCleanupFake()
	f.permitMode = "deny"
	e := newCleanupEngine(t, f)
	task := makeMoveTask(t, e, f, t.TempDir(), []int64{52, 53}, 20000)
	rep, err := e.RunCleanup(context.Background(), task, runCleanupOpts())
	if err != nil {
		t.Fatalf("许可拒绝应落账而非裸错误: %v", err)
	}
	if rep.Deleted != 0 || rep.Retained != 2 || rep.State != batchPartial {
		t.Fatalf("报告不符: %+v", rep)
	}
	assertAllPresent(t, task)
}

// 许可绑定异常（错挑战/错身份/过期）→ 不删除。
func TestCleanupPermitBinding(t *testing.T) {
	requireWindows(t)
	for _, fault := range []string{"challenge", "identity", "expired"} {
		f := newCleanupFake()
		f.permitFault = fault
		e := newCleanupEngine(t, f)
		task := makeMoveTask(t, e, f, t.TempDir(), []int64{54}, 20000)
		rep, err := e.RunCleanup(context.Background(), task, runCleanupOpts())
		if err != nil || rep.Deleted != 0 {
			t.Fatalf("许可绑定异常 %s 不应删除: %+v %v", fault, rep, err)
		}
		assertAllPresent(t, task)
	}
}

// D09：同大小同时间替换源文件 → 对象 ID 识别，替代物绝不删除。
func TestCleanupSourceReplaced(t *testing.T) {
	requireWindows(t)
	f := newCleanupFake()
	e := newCleanupEngine(t, f)
	task := makeMoveTask(t, e, f, t.TempDir(), []int64{55, 56}, 60000)
	victim := task.Files[0]
	li, err := os.Lstat(victim.Path)
	if err != nil {
		t.Fatal(err)
	}
	// 删除后重建同大小文件，并回写修改时间。
	if err := os.Remove(victim.Path); err != nil {
		t.Fatal(err)
	}
	movetest.WriteFile(t, victim.Path, 57, victim.Size)
	if err := os.Chtimes(victim.Path, li.ModTime(), li.ModTime()); err != nil {
		t.Fatal(err)
	}
	_, err = e.RunCleanup(context.Background(), task, runCleanupOpts())
	var pe *Error
	if !errors.As(err, &pe) || pe.Code != moveproto.SourceChanged {
		t.Fatalf("替换源应拒绝: %v", err)
	}
	// 替代物完整保留，整批 0 删除（第二个源文件同样保留）。
	if movetest.MustHash(t, victim.Path) != movetest.Checksum(movetest.Bytes(57, victim.Size)) {
		t.Fatal("替代物被改动")
	}
	if movetest.MustHash(t, task.Files[1].Path) != task.Files[1].SHA256 {
		t.Fatal("第二个源文件应保留")
	}
}

// D10：同对象写入同长度新内容 → 全哈希拒绝；硬链接与额外数据流拒绝冻结。
func TestCleanupSourceRewritten(t *testing.T) {
	requireWindows(t)
	f := newCleanupFake()
	e := newCleanupEngine(t, f)
	task := makeMoveTask(t, e, f, t.TempDir(), []int64{58}, 50000)
	victim := task.Files[0]
	// 同对象覆盖同长度不同内容，并回写修改时间。
	li, err := os.Lstat(victim.Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(victim.Path, movetest.Bytes(59, victim.Size), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(victim.Path, li.ModTime(), li.ModTime()); err != nil {
		t.Fatal(err)
	}
	_, err = e.RunCleanup(context.Background(), task, runCleanupOpts())
	if err == nil {
		t.Fatal("同对象改写应拒绝")
	}
	if movetest.MustHash(t, victim.Path) != movetest.Checksum(movetest.Bytes(59, victim.Size)) {
		t.Fatal("源文件被改动")
	}
	// 硬链接拒绝冻结。
	dir2 := t.TempDir()
	p2 := filepath.Join(dir2, "链接.mkv")
	movetest.WriteFile(t, p2, 60, 10000)
	link := filepath.Join(dir2, "硬链接.mkv")
	lp, _ := windows.UTF16PtrFromString(link)
	op, _ := windows.UTF16PtrFromString(p2)
	if err := windows.CreateHardLink(lp, op, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := e.PrepareMove([]string{p2}, "dir-root-fake"); err == nil {
		t.Fatal("硬链接源应拒绝冻结")
	}
	// 额外数据流拒绝冻结。
	dir3 := t.TempDir()
	p3 := filepath.Join(dir3, "流.mkv")
	movetest.WriteFile(t, p3, 61, 10000)
	if err := os.WriteFile(p3+":ads", []byte("hidden"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.PrepareMove([]string{p3}, "dir-root-fake"); err == nil {
		t.Fatal("额外数据流源应拒绝冻结")
	}
}

// D11：第 3 个文件无法取得受控句柄 → 不启动第 1 个删除，整批保留。
func TestCleanupHandleUnavailable(t *testing.T) {
	requireWindows(t)
	f := newCleanupFake()
	e := newCleanupEngine(t, f)
	task := makeMoveTask(t, e, f, t.TempDir(), []int64{62, 63, 64}, 30000)
	// 独占打开第 3 个文件（无共享），受控句柄无法取得。
	p, _ := windows.UTF16PtrFromString(task.Files[2].Path)
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	_, err = e.RunCleanup(context.Background(), task, runCleanupOpts())
	var pe *Error
	if !errors.As(err, &pe) || pe.Code != moveproto.DeleteDenied {
		t.Fatalf("句柄不可得应拒绝: %v", err)
	}
	for _, i := range []int{0, 1} {
		if movetest.MustHash(t, task.Files[i].Path) != task.Files[i].SHA256 {
			t.Fatalf("第 %d 个文件应保留", i+1)
		}
	}
	// 第 3 个被独占锁定，只核验存在与长度（打开会共享冲突）。
	if li, err := os.Lstat(task.Files[2].Path); err != nil || li.Size() != task.Files[2].Size {
		t.Fatal("第 3 个文件应保留")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.checks) != 0 || f.resultCalls != 0 {
		t.Fatal("屏障失败不应有任何删除动作")
	}
}

// D12：受控句柄持有期间，写入、改名、删除均被共享规则阻止。
func TestCleanupControlledHandleBlocks(t *testing.T) {
	requireWindows(t)
	dir := t.TempDir()
	p := filepath.Join(dir, "受控.mkv")
	movetest.WriteFile(t, p, 65, 20000)
	h, err := openControlled(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("overwrite"), 0600); err == nil {
		t.Fatal("持有句柄期间写入应被阻止")
	}
	if err := os.Rename(p, filepath.Join(dir, "改名.mkv")); err == nil {
		t.Fatal("持有句柄期间改名应被阻止")
	}
	if err := os.Remove(p); err == nil {
		t.Fatal("持有句柄期间删除应被阻止")
	}
	closeControlled(h)
	// 关闭后操作恢复可用（此处仅验证删除可行）。
	if err := os.Remove(p); err != nil {
		t.Fatalf("关闭后删除应可行: %v", err)
	}
}

// D13：第 2 个删除注入失败 → 仅第 1 个清理成功，后续立即停止；
// 重试只处理剩余文件，远端无需重传。
func TestCleanupDeleteFailureStops(t *testing.T) {
	requireWindows(t)
	f := newCleanupFake()
	e := newCleanupEngine(t, f)
	task := makeMoveTask(t, e, f, t.TempDir(), []int64{66, 67, 68}, 25000)
	faultDelete = func(fileID string) error {
		if fileID == task.Files[1].FileID {
			return errors.New("防病毒软件拒绝操作")
		}
		return nil
	}
	t.Cleanup(func() { faultDelete = nil })
	rep, err := e.RunCleanup(context.Background(), task, runCleanupOpts())
	if err != nil {
		t.Fatalf("删除失败应落账: %v", err)
	}
	if rep.Deleted != 1 || rep.State != batchPartial {
		t.Fatalf("报告不符: %+v", rep)
	}
	if _, err := os.Lstat(task.Files[0].Path); !os.IsNotExist(err) {
		t.Fatal("第 1 个文件应已清理")
	}
	for _, i := range []int{1, 2} {
		if movetest.MustHash(t, task.Files[i].Path) != task.Files[i].SHA256 {
			t.Fatalf("第 %d 个文件应保留", i+1)
		}
	}
	f.mu.Lock()
	if f.checks[task.Files[2].FileID] != 0 {
		f.mu.Unlock()
		t.Fatal("失败后不应继续查询第 3 个许可")
	}
	f.mu.Unlock()
	// 清除故障后重试：只处理剩余两个。
	faultDelete = nil
	rep2, err := e.RetryCleanup(context.Background(), task, runCleanupOpts())
	if err != nil || rep2.State != batchDone || rep2.Deleted != 3 {
		t.Fatalf("重试失败: %+v %v", rep2, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.checks[task.Files[0].FileID] != 1 {
		t.Fatal("成功项不应重新查询许可")
	}
}

// D14：四个宕机点分别区分已清理/未清理/未知。
func TestCleanupCrashRecovery(t *testing.T) {
	requireWindows(t)
	t.Run("意图后未删除", func(t *testing.T) {
		f := newCleanupFake()
		e := newCleanupEngine(t, f)
		task := makeMoveTask(t, e, f, t.TempDir(), []int64{69}, 20000)
		faultDelete = func(string) error { return errSimulatedCrash }
		t.Cleanup(func() { faultDelete = nil })
		if _, err := e.RunCleanup(context.Background(), task, runCleanupOpts()); !errors.Is(err, errSimulatedCrash) {
			t.Fatalf("应模拟宕机: %v", err)
		}
		assertAllPresent(t, task) // 原对象仍在 → 未清理
		faultDelete = nil
		e2, _ := New(e.Dir)
		e2.Client, e2.Base = e.Client, e.Base
		rep, err := e2.RetryCleanup(context.Background(), task, runCleanupOpts())
		if err != nil || rep.Deleted != 1 || rep.State != batchDone {
			t.Fatalf("恢复后应完成清理: %+v %v", rep, err)
		}
	})
	t.Run("删除标记后未关闭", func(t *testing.T) {
		f := newCleanupFake()
		e := newCleanupEngine(t, f)
		task := makeMoveTask(t, e, f, t.TempDir(), []int64{70}, 20000)
		faultAfterDelete = func(string) error { return errSimulatedCrash }
		t.Cleanup(func() { faultAfterDelete = nil })
		if _, err := e.RunCleanup(context.Background(), task, runCleanupOpts()); !errors.Is(err, errSimulatedCrash) {
			t.Fatalf("应模拟宕机: %v", err)
		}
		// 延迟关闭等价于进程退出时 OS 关闭句柄：原对象已删除，
		// 但结果未入库 → 不能假定成功，必须标记未知。
		if _, err := os.Lstat(task.Files[0].Path); !os.IsNotExist(err) {
			t.Fatal("句柄关闭后原对象应已删除")
		}
		faultAfterDelete = nil
		e2, _ := New(e.Dir)
		e2.Client, e2.Base = e.Client, e.Base
		rep, err := e2.RetryCleanup(context.Background(), task, runCleanupOpts())
		if err != nil || rep.Unknown != 1 || rep.State != batchUnknown {
			t.Fatalf("缺失原件应标记未知: %+v %v", rep, err)
		}
		// 用户核实后确认对账。
		rep2, err := e2.ConfirmCleanup(task.BatchID, task.Files[0].FileID, moveproto.CleanupDeleted)
		if err != nil || rep2.State != batchDone || rep2.Deleted != 1 {
			t.Fatalf("用户确认后应完成: %+v %v", rep2, err)
		}
	})
	t.Run("关闭后未入库", func(t *testing.T) {
		f := newCleanupFake()
		e := newCleanupEngine(t, f)
		task := makeMoveTask(t, e, f, t.TempDir(), []int64{71}, 20000)
		faultAfterClose = func(string) error { return errSimulatedCrash }
		t.Cleanup(func() { faultAfterClose = nil })
		if _, err := e.RunCleanup(context.Background(), task, runCleanupOpts()); !errors.Is(err, errSimulatedCrash) {
			t.Fatalf("应模拟宕机: %v", err)
		}
		faultAfterClose = nil
		e2, _ := New(e.Dir)
		e2.Client, e2.Base = e.Client, e.Base
		rep, err := e2.RetryCleanup(context.Background(), task, runCleanupOpts())
		if err != nil || rep.Unknown != 1 {
			t.Fatalf("关闭后宕机应标记未知: %+v %v", rep, err)
		}
		// 用户确认保留（原件确实缺失但用户选择按保留对账）。
		rep2, err := e2.ConfirmCleanup(task.BatchID, task.Files[0].FileID, moveproto.CleanupKept)
		if err != nil || rep2.Retained != 1 {
			t.Fatalf("确认保留失败: %+v %v", rep2, err)
		}
	})
	t.Run("结果入库后宕机", func(t *testing.T) {
		f := newCleanupFake()
		e := newCleanupEngine(t, f)
		task := makeMoveTask(t, e, f, t.TempDir(), []int64{72}, 20000)
		rep, err := e.RunCleanup(context.Background(), task, runCleanupOpts())
		if err != nil || rep.Deleted != 1 {
			t.Fatalf("首次清理失败: %+v %v", rep, err)
		}
		f.mu.Lock()
		calls := f.resultCalls
		f.mu.Unlock()
		e2, _ := New(e.Dir)
		e2.Client, e2.Base = e.Client, e.Base
		rep2, err := e2.RunCleanup(context.Background(), task, runCleanupOpts())
		if err != nil || rep2.State != batchDone {
			t.Fatalf("入库后重启应幂等: %+v %v", rep2, err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.resultCalls != calls {
			t.Fatal("入库后重启不应重复对账")
		}
	})
}

// D15：取消与永久保留后不再启动新删除。
func TestCleanupCancelAndKeep(t *testing.T) {
	requireWindows(t)
	f := newCleanupFake()
	e := newCleanupEngine(t, f)
	task := makeMoveTask(t, e, f, t.TempDir(), []int64{73, 74}, 20000)
	if err := e.CancelCleanup(task.BatchID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.RunCleanup(context.Background(), task, runCleanupOpts()); err == nil {
		t.Fatal("取消后不应清理")
	}
	assertAllPresent(t, task)
	// 显式恢复后可继续。
	rep, err := e.RetryCleanup(context.Background(), task, runCleanupOpts())
	if err != nil || rep.Deleted != 2 {
		t.Fatalf("显式恢复失败: %+v %v", rep, err)
	}
	// 另一批：永久保留。
	task2 := makeMoveTask(t, e, f, t.TempDir(), []int64{75, 76}, 20000)
	faultDelete = func(string) error { return errors.New("拒绝") }
	t.Cleanup(func() { faultDelete = nil })
	if _, err := e.RunCleanup(context.Background(), task2, runCleanupOpts()); err != nil {
		t.Fatal(err)
	}
	faultDelete = nil
	rep2, err := e.KeepCleanup(task2.BatchID)
	if err != nil || rep2.State != batchKept || rep2.Retained != 2 {
		t.Fatalf("永久保留失败: %+v %v", rep2, err)
	}
	if _, err := e.RunCleanup(context.Background(), task2, runCleanupOpts()); err == nil {
		t.Fatal("永久保留后不应清理")
	}
	if _, err := e.RetryCleanup(context.Background(), task2, runCleanupOpts()); err == nil {
		t.Fatal("永久保留后重试应拒绝")
	}
	assertAllPresent(t, task2)
}

// D16：A 已清理后同路径出现新 A，重试只处理 B，新 A 完整保留。
func TestCleanupNewFileAtOldPath(t *testing.T) {
	requireWindows(t)
	f := newCleanupFake()
	e := newCleanupEngine(t, f)
	task := makeMoveTask(t, e, f, t.TempDir(), []int64{77, 78}, 20000)
	faultDelete = func(fileID string) error {
		if fileID == task.Files[1].FileID {
			return errors.New("拒绝")
		}
		return nil
	}
	t.Cleanup(func() { faultDelete = nil })
	rep, err := e.RunCleanup(context.Background(), task, runCleanupOpts())
	if err != nil || rep.Deleted != 1 {
		t.Fatalf("首次清理应只删 A: %+v %v", rep, err)
	}
	// 同路径下载新 A（不同内容、不同对象）。
	newContent := movetest.Bytes(79, task.Files[0].Size)
	if err := os.WriteFile(task.Files[0].Path, newContent, 0600); err != nil {
		t.Fatal(err)
	}
	faultDelete = nil
	f.mu.Lock()
	checksA := f.checks[task.Files[0].FileID]
	f.mu.Unlock()
	rep2, err := e.RetryCleanup(context.Background(), task, runCleanupOpts())
	if err != nil || rep2.State != batchDone || rep2.Deleted != 2 {
		t.Fatalf("重试应只处理 B: %+v %v", rep2, err)
	}
	// 新 A 完整保留，且从未被查询许可或尝试删除。
	if movetest.MustHash(t, task.Files[0].Path) != movetest.Checksum(newContent) {
		t.Fatal("新 A 被改动")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.checks[task.Files[0].FileID] != checksA {
		t.Fatal("新 A 不应被查询许可")
	}
}

// D18：目标保护不可用（CanMove=false）→ 冻结搬移即拒绝，提示仅复制。
func TestMovePrepareDeniedNoProtection(t *testing.T) {
	requireWindows(t)
	f := newCleanupFake()
	f.canMove = false
	e := newCleanupEngine(t, f)
	p := filepath.Join(t.TempDir(), "保护.mkv")
	movetest.WriteFile(t, p, 82, 30000)
	_, err := e.PrepareMove([]string{p}, "dir-root-fake")
	var pe *Error
	if !errors.As(err, &pe) || pe.Code != moveproto.Denied {
		t.Fatalf("保护不可用应拒绝搬移: %v", err)
	}
	// 仅复制仍可用。
	if _, err := e.Prepare([]string{p}, "dir-root-fake"); err != nil {
		t.Fatalf("仅复制不应受影响: %v", err)
	}
}

// D17：删除成功但通知丢失 → 本地结果已提交，重入只重发结果。
func TestCleanupNotifyLost(t *testing.T) {
	requireWindows(t)
	f := newCleanupFake()
	f.resultDown = true
	e := newCleanupEngine(t, f)
	task := makeMoveTask(t, e, f, t.TempDir(), []int64{80, 81}, 20000)
	rep, err := e.RunCleanup(context.Background(), task, runCleanupOpts())
	if err != nil {
		t.Fatalf("通知丢失应落账: %v", err)
	}
	if rep.Deleted != 1 || rep.State != batchPartial {
		t.Fatalf("报告不符: %+v", rep)
	}
	if _, err := os.Lstat(task.Files[0].Path); !os.IsNotExist(err) {
		t.Fatal("第 1 个文件应已清理")
	}
	if movetest.MustHash(t, task.Files[1].Path) != task.Files[1].SHA256 {
		t.Fatal("通知丢失后第 2 个文件应保留")
	}
	// 恢复通知后重试：重发第 1 个结果，继续第 2 个。
	f.mu.Lock()
	f.resultDown = false
	f.mu.Unlock()
	rep2, err := e.RetryCleanup(context.Background(), task, runCleanupOpts())
	if err != nil || rep2.State != batchDone || rep2.Deleted != 2 {
		t.Fatalf("恢复后应完成: %+v %v", rep2, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.results[task.Files[0].FileID] != moveproto.CleanupDeleted || f.results[task.Files[1].FileID] != moveproto.CleanupDeleted {
		t.Fatal("对账结果不符")
	}
	if f.checks[task.Files[0].FileID] != 1 {
		t.Fatal("成功项不应重新核验")
	}
}
