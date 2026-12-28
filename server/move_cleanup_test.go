//go:build windows

package main

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"liteplay/server/internal/moveproto"
	"liteplay/server/internal/movesource"
	"liteplay/server/internal/movetest"
)

// D 阶段端到端：真实 TLS ＋ 真实接收端 ＋ 真实 Windows 源清理。
// 传输发布后源仍保留；删除闸门通过后才清理；保护副本保留期不释放；
// 重启后幂等；播放计量零污染。
func TestMoveEndToEnd(t *testing.T) {
	eng, m, ts, meter, tree, _, _ := transferFixture(t)
	p1 := filepath.Join(tree.SourceA, "搬一.mkv")
	movetest.WriteFile(t, p1, 111, 400000)
	p2 := filepath.Join(tree.SourceB, "搬二.mp4")
	movetest.WriteFile(t, p2, 112, 600000)
	caps, err := eng.Capabilities()
	if err != nil {
		t.Fatal(err)
	}
	if !caps.CanMove {
		t.Fatal("可写目标应支持搬移")
	}
	task, err := eng.PrepareMove([]string{p1, p2}, caps.RootDirID)
	if err != nil {
		t.Fatal(err)
	}
	if task.Mode != "move" || task.Files[0].Identity == "" {
		t.Fatalf("搬移清单冻结不符: %+v", task)
	}
	if err := eng.SaveTask(task); err != nil {
		t.Fatal(err)
	}
	if err := eng.Submit(task); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	rec, err := eng.Run(ctx, task, movesource.RunOptions{MaxMbps: 100, PollEvery: 50 * time.Millisecond})
	if err != nil || len(rec.Files) != 2 {
		t.Fatalf("传输失败: %+v %v", rec, err)
	}
	// Run 本身不删除任何源文件。
	for _, p := range []string{p1, p2} {
		if _, err := os.Lstat(p); err != nil {
			t.Fatal("传输阶段源文件被删除")
		}
	}
	// 删除闸门。
	rep, err := eng.RunCleanup(ctx, task, movesource.RunOptions{PollEvery: 50 * time.Millisecond})
	if err != nil || rep.State != "done" || rep.Deleted != 2 || rep.Unknown != 0 {
		t.Fatalf("清理报告不符: %+v %v", rep, err)
	}
	for _, p := range []string{p1, p2} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatalf("源文件未清理: %s", filepath.Base(p))
		}
	}
	// 目标与保护副本完好。
	for i, p := range []string{p1, p2} {
		name := filepath.Base(p)
		if movetest.MustHash(t, filepath.Join(tree.Target, name)) != task.Files[i].SHA256 {
			t.Fatalf("目标哈希不符 %s", name)
		}
		pp := filepath.Join(tree.Target, ".lpmove-keep", "p", task.BatchID, task.Files[i].FileID)
		if movetest.MustHash(t, pp) != task.Files[i].SHA256 {
			t.Fatal("保护副本不符")
		}
	}
	// 接收端对账一致。
	sum, err := m.sink.CleanupOverview(task.BatchID)
	if err != nil || sum.Deleted != 2 || !sum.Complete {
		t.Fatalf("接收端对账不符: %+v %v", sum, err)
	}
	// 保护副本保留期内不释放。
	if n, err := m.sink.ReleaseProtect(task.BatchID); err != nil || n != 0 {
		t.Fatalf("保留期内不应释放: %d %v", n, err)
	}
	// 播放计量零污染。
	if stats := meter.window(time.Now()); stats.Requests != 0 {
		t.Fatalf("播放计数 %+v", stats)
	}
	meter.Lock()
	used := meter.state.Used
	meter.Unlock()
	if used != 0 {
		t.Fatalf("播放额度 %d", used)
	}
	// D17：重启引擎（新实例、同状态目录、真实钉扎 TLS）再请求完成状态。
	eng2, err := movesource.New(eng.Dir)
	if err != nil {
		t.Fatal(err)
	}
	eng2.Base = ts.URL
	task2, err := eng2.LoadTask(task.BatchID)
	if err != nil {
		t.Fatal(err)
	}
	rep2, err := eng2.RunCleanup(ctx, task2, movesource.RunOptions{PollEvery: 50 * time.Millisecond})
	if err != nil || rep2.State != "done" || rep2.Deleted != 2 {
		t.Fatalf("重启后幂等失败: %+v %v", rep2, err)
	}
	// 重启后目标独立回读仍通过。
	for i, p := range []string{p1, p2} {
		if movetest.MustHash(t, filepath.Join(tree.Target, filepath.Base(p))) != task.Files[i].SHA256 {
			t.Fatal("重启后目标被改动")
		}
	}
	tree.VerifyOutside(t)
}

// D01 端到端：仅复制批次整批成功后不转入清理，源全部保留。
func TestMoveCopyModeKeepsSources(t *testing.T) {
	eng, _, _, _, tree, _, _ := transferFixture(t)
	p1 := filepath.Join(tree.SourceA, "只复制.mkv")
	movetest.WriteFile(t, p1, 113, 300000)
	caps, err := eng.Capabilities()
	if err != nil {
		t.Fatal(err)
	}
	task, err := eng.Prepare([]string{p1}, caps.RootDirID)
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Submit(task); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if _, err := eng.Run(ctx, task, movesource.RunOptions{MaxMbps: 100, PollEvery: 50 * time.Millisecond}); err != nil {
		t.Fatalf("复制失败: %v", err)
	}
	if _, err := eng.RunCleanup(ctx, task, movesource.RunOptions{PollEvery: 50 * time.Millisecond}); err == nil {
		t.Fatal("仅复制不应清理")
	}
	if movetest.MustHash(t, p1) != task.Files[0].SHA256 {
		t.Fatal("源文件被改动")
	}
	if movetest.MustHash(t, filepath.Join(tree.Target, "只复制.mkv")) != task.Files[0].SHA256 {
		t.Fatal("目标哈希不符")
	}
	tree.VerifyOutside(t)
}

// CLI 在线冒烟：真实二进制 import → enroll → move -yes → cleanup-status，
// 全程真实 TLS（绑定协议固定端口 7099）；输出不回显一次性秘密。
func TestMoveCLISmoke(t *testing.T) {
	a, m, tree := moveFixture(t)
	meter := &remoteMeter{dir: t.TempDir(), limit: 10 << 30}
	ln, err := net.Listen("tcp", "127.0.0.1:7099")
	if err != nil {
		t.Skip("7099 端口被占用，跳过 CLI 冒烟")
	}
	var ts *httptest.Server
	ts = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.playbackOnly(ts.Listener.Addr().String(), meter).ServeHTTP(w, r)
	}))
	ts.Listener = ln
	leaf, der := engineLeafCert(t)
	ts.TLS = &tls.Config{Certificates: []tls.Certificate{leaf}}
	ts.StartTLS()
	t.Cleanup(ts.Close)
	bin := filepath.Join(t.TempDir(), "liteplay-move.exe")
	build := exec.Command("go", "build", "-o", bin, "./cmd/liteplay-move")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("CLI 构建失败: %v %s", err, out)
	}
	e, secret, err := m.sink.CreateEnrollment("CLI电脑", "", 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	secretB64 := base64.StdEncoding.EncodeToString(secret)
	b := moveproto.Binding{
		Protocol: moveproto.Version, Instance: m.sink.Instance(),
		RelayHost: "127.0.0.1", RelayPort: 7099,
		Certificate: base64.StdEncoding.EncodeToString(der),
		Enrollment:  e.ID, Secret: secretB64,
		Expires: time.Now().Add(10 * time.Minute).UnixMilli(),
		Alias:   "CLI电脑", Fingerprint: moveproto.Fingerprint(der),
	}
	raw, _ := json.Marshal(b)
	bindFile := filepath.Join(t.TempDir(), "绑定.lpmove")
	if err := os.WriteFile(bindFile, raw, 0600); err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	var allOut strings.Builder
	run := func(args ...string) string {
		cmd := exec.Command(bin, append([]string{"-data", dataDir}, args...)...)
		out, err := cmd.CombinedOutput()
		allOut.Write(out)
		if err != nil {
			t.Fatalf("CLI %v 失败: %v\n%s", args, err, out)
		}
		return string(out)
	}
	run("import", bindFile)
	run("enroll", "-alias", "CLI电脑")
	p1 := filepath.Join(tree.SourceA, "CLI搬移.mkv")
	sum := movetest.WriteFile(t, p1, 115, 250000)
	out := run("move", "-dir", m.sink.ScopeID(), "-yes", "-mbps", "100", p1)
	if !strings.Contains(out, "搬移完成") {
		t.Fatalf("move 输出不符: %s", out)
	}
	if _, err := os.Lstat(p1); !os.IsNotExist(err) {
		t.Fatal("CLI 搬移未清理源文件")
	}
	if movetest.MustHash(t, filepath.Join(tree.Target, "CLI搬移.mkv")) != sum {
		t.Fatal("目标哈希不符")
	}
	// 从登记行提取完整批次编号（报告行只显示短编号）。
	var batchID string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "批次 ") && strings.Contains(line, "已登记") {
			batchID = strings.Fields(line)[1]
			break
		}
	}
	if batchID == "" {
		t.Fatal("输出未含批次编号")
	}
	st := run("cleanup-status", "-batch", batchID)
	if !strings.Contains(st, "已清理 1") || !strings.Contains(st, "done") {
		t.Fatalf("cleanup-status 输出不符: %s", st)
	}
	// 秘密不回显。
	if strings.Contains(allOut.String(), secretB64) {
		t.Fatal("CLI 输出泄漏一次性秘密")
	}
	tree.VerifyOutside(t)
}
