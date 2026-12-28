package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"liteplay/server/internal/moveproto"
	"liteplay/server/internal/movesource"
	"liteplay/server/internal/movetest"
	"liteplay/server/internal/relay"
)

// 首次绑定 -> 更换同地址的中转证书 -> 回退。只在回环运行，真实 TLS、反向连接及助手帧协议。
func TestMoveRelayMigration(t *testing.T) {
	a, m, tree := moveFixture(t)
	pc, rc := net.Pipe()
	dir := t.TempDir()
	proxy := newMoveProxy(pc, dir, func() bool { return false })
	a.move = proxy
	done := make(chan struct{})
	go func() { defer close(done); serveMoveBridge(rc, m, func() bool { return true }) }()
	defer func() { proxy.close(); <-done }()
	first, old, err := relay.Generate("127.0.0.1")
	check(t, err)
	second, next, err := relay.Generate("127.0.0.1")
	check(t, err)
	var clients []*movesource.Engine
	run := func(c relay.Credentials, link relay.Link, name string) {
		t.Helper()
		l, err := net.Listen("tcp4", "127.0.0.1:7099")
		check(t, err)
		defer l.Close()
		go c.Serve(l)
		ctx, cancel := context.WithCancel(t.Context())
		stopped := make(chan struct{})
		go func() { defer close(stopped); a.runRemote(ctx, dir, "127.0.0.2", remoteConfig{link, true, 1}) }()
		defer func() { cancel(); <-stopped }()
		until := time.Now().Add(12 * time.Second)
		for a.route.Load() == nil && time.Now().Before(until) {
			time.Sleep(20 * time.Millisecond)
		}
		info := a.route.Load()
		if info == nil {
			t.Fatal("中转未就绪")
		}
		for _, oldEngine := range clients {
			if _, err := oldEngine.Capabilities(); err == nil {
				t.Fatal("旧电脑授权在换绑后仍有效")
			}
		}
		en, secret, err := m.sink.CreateEnrollment("样本电脑", "", time.Minute)
		check(t, err)
		raw, err := json.Marshal(moveproto.Binding{Protocol: moveproto.Version, Instance: m.sink.Instance(), RelayHost: link.IP, RelayPort: 7099,
			Certificate: base64.StdEncoding.EncodeToString(info.Certificate), Fingerprint: moveproto.Fingerprint(info.Certificate),
			Enrollment: en.ID, Secret: base64.StdEncoding.EncodeToString(secret), Expires: en.Expires, Alias: "样本电脑"})
		check(t, err)
		eng, err := movesource.New(t.TempDir())
		check(t, err)
		_, err = eng.ImportBinding(raw)
		check(t, err)
		_, err = eng.Enroll("样本电脑")
		check(t, err)
		clients = append(clients, eng)
		check(t, proxy.bindRelay(link.Certificate, info.Certificate))
		caps, err := eng.Capabilities()
		check(t, err)
		path := filepath.Join(tree.SourceA, name)
		movetest.WriteFile(t, path, 76, 600000)
		task, err := eng.Prepare([]string{path}, caps.RootDirID)
		check(t, err)
		check(t, eng.Submit(task))
		tc, stop := context.WithTimeout(ctx, 30*time.Second)
		defer stop()
		_, err = eng.Run(tc, task, movesource.RunOptions{PollEvery: 50 * time.Millisecond})
		check(t, err)
		if movetest.MustHash(t, path) != movetest.MustHash(t, filepath.Join(tree.Target, name)) {
			t.Fatal("迁移校验失败")
		}
		if _, err = os.Stat(path); err != nil {
			t.Fatal("复制误删源")
		}
		if stats := info.meter.window(time.Now()); stats.Requests != 0 || stats.Replaced != 0 {
			t.Fatal("上传影响播放计量")
		}
	}
	run(first, old, "old.mp4")
	run(second, next, "new.mp4")
	run(first, old, "rollback.mp4")
	tree.VerifyOutside(t)
}
