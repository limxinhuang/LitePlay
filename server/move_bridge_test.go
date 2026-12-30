package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"liteplay/server/internal/movesink"
	"liteplay/server/internal/movesource"
	"liteplay/server/internal/movetest"
)

func TestMoveReceiverBridge(t *testing.T) {
	var puts atomic.Int32
	e, m, _, _, tree, a, _ := transferFixtureWithFilter(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "PUT" && puts.Add(1) == 1 {
				// 模拟公网请求读超时，代理只读到一部分，再通过助手协议结算。
				r.Body = io.NopCloser(io.LimitReader(r.Body, 50000))
			}
			next.ServeHTTP(w, r)
		})
	})
	pc, rc := net.Pipe()
	proxy := newMoveProxy(pc, "", func() bool { return false })

	gate := &access{move: proxy}
	done := make(chan struct{})
	go func() { defer close(done); serveMoveBridge(rc, m, func() bool { return true }) }()
	defer func() {
		proxy.close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("断开后助手未停止")
		}
	}()
	if res := moveCall(gate, "POST", "/move/v1/../../move-settings", "{}", "", nil); res.Code == 200 {
		t.Fatal("公网请求进入管理操作")
	}
	cookie := adminLogin(t, a)
	// 在已完成绑定的 TLS 客户端与接收端之间插入真实帧协议。
	a.move = proxy
	if w := adminCall(t, a, "GET", "move-status", "", cookie); w.Code != 200 {
		t.Fatal(w.Code)
	}
	caps, err := e.Capabilities()
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(tree.SourceA, "测试.mkv")
	movetest.WriteFile(t, src, 85, 270000)
	task, err := e.Prepare([]string{src}, caps.RootDirID)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Submit(task); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if _, err = e.Run(ctx, task, movesource.RunOptions{PollEvery: 20 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	if movetest.MustHash(t, src) != movetest.MustHash(t, filepath.Join(tree.Target, "测试.mkv")) {
		t.Fatal("内容不一致")
	}
	_, used, reserved, _ := m.sink.QuotaOverview()
	if puts.Load() != 2 || used != 270000+50000 || reserved != 0 {
		t.Fatalf("中断后应仅补传一次并按实际流量结算: puts=%d used=%d reserved=%d", puts.Load(), used, reserved)
	}
	if w := adminCall(t, a, "POST", "move-settings", `{"enabled":false,"configVersion":0}`, cookie); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if _, err := e.Capabilities(); err == nil {
		t.Fatal("关闭后仍接受请求")
	}
	proxy.close()
	if w := adminCall(t, a, "GET", "move-status", "", cookie); w.Code != http.StatusServiceUnavailable {
		t.Fatal(w.Code)
	}
}

func TestMovePrivateDirectories(t *testing.T) {
	dir := t.TempDir()
	hidden := filepath.Join("Media", movesink.StagingName)
	if err := os.MkdirAll(filepath.Join(dir, hidden), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, hidden, "a.mp4"), []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, scope := range []*libraryScope{singleScope("."), singleScope("Media"), {whole: true, single: "."}} {
		items, err := scope.readFolder(root, "Media")
		if err != nil || len(items) != 0 {
			t.Fatal("暂存目录可见", err)
		}
		if scope.allows(hidden, true) || validDirectory(hidden) {
			t.Fatal("暂存区可被选为媒体源")
		}
		if f, err := openMember(root, filepath.Join(hidden, "a.mp4")); err == nil {
			f.Close()
			t.Fatal("可直接读取暂存区")
		}
	}
}
