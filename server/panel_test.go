package main

import (
	"context"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"liteplay/server/internal/movetest"
	"liteplay/server/internal/relay"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testPanel(t *testing.T) *panel {
	t.Helper()
	salt := make([]byte, 16)
	key, err := pbkdf2.Key(sha256.New, "setup-password", salt, 600000, 32)
	check(t, err)
	b, _ := json.Marshal(panelPassword{hex.EncodeToString(salt), hex.EncodeToString(key), true})
	file := filepath.Join(t.TempDir(), "admin.json")
	check(t, os.WriteFile(file, b, 0600))
	return &panel{host: "192.168.1.2:8443", passwordFile: file}
}

func TestHostBoundary(t *testing.T) {
	p := testPanel(t)
	var cookie *http.Cookie
	origin := "https://" + p.host
	called := 0
	p.control = func(head, data []byte) ([]byte, error) {
		called++
		if !strings.Contains(string(head), `"op":"update"`) || len(data) != 100 {
			t.Error("bad payload")
		}
		return []byte("{}"), nil
	}
	post := func(path, body, from string, want int) *http.Cookie {
		t.Helper()
		r := httptest.NewRequest("POST", origin+path, strings.NewReader(body))
		r.RemoteAddr = "192.168.1.8:3000"
		r.Header.Set("Origin", from)
		r.Header.Set("X-LitePlay", "1")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("path %s: %d, expected %d", path, w.Code, want)
		}
		if cs := w.Result().Cookies(); len(cs) > 0 {
			return cs[0]
		}
		return nil
	}
	login := "{\"password\":\"setup-password\"}"
	post("/host/status", "{}", origin, 401)
	post("/host/login", login, "https://untrusted.invalid", 403)
	cookie = post("/host/login", login, origin, 200)
	if cookie == nil || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("cookie")
	}
	post("/host/status", "{}", origin, 403)
	old := cookie
	cookie = post("/host/password", "{\"password\":\"setup-password\",\"next\":\"new-password!\"}", origin, 200)
	post("/host/update", strings.Repeat("x", 100), origin, 200)
	post("/admin/api/../../health", "{}", origin, 403)
	post("/host/shell", "{}", origin, 404)
	post("/host/mount", "{\"path\":\"/\"}", origin, 400)
	post("/host/status", "{}", "", 403)
	post("/host/logout", "{}", origin, 204)
	post("/host/status", "{}", origin, 401)
	cookie = old
	post("/host/status", "{}", origin, 401)
	post("/host/login", login, origin, 401)
	if called != 1 {
		t.Fatal("unexpected privileged call")
	}
}
func TestHostBrowser(t *testing.T) {
	if os.Getenv("LITEPLAY_BROWSER_TEST") != "1" {
		t.Skip("Playwright")
	}
	p := testPanel(t)
	s, _, _ := fixture(t)
	versions, setupError := newRenditions(s, t.TempDir())
	check(t, setupError)
	s.versions = versions
	attachTestDisk(t, s)
	a := newAccess(s)
	a.issueDevice("测试手机")
	// E3：接入搬移接收助手（隔离临时目录，默认关闭）与中转绑定材料。
	tree := movetest.NewTree(t)
	m, err := newMoveService(tree.Target, tree.Data, "volume-test00000000000000000001", "测试媒体盘", "")
	check(t, err)
	t.Cleanup(m.close)
	a.move = m
	a.host = "192.168.1.2:8080"
	player := httptest.NewServer(http.HandlerFunc(a.localHTTP))
	defer player.Close()
	p.playerAddr = player.Listener.Addr().String()
	p.issueCode = a.command
	p.control = func(header, data []byte) ([]byte, error) {
		resp, _ := json.Marshal(map[string]any{"uuid": "0123456789ABCDEF", "disks": []any{map[string]any{"uuid": "0123456789ABCDEF", "fs": "ext4", "size": 2000400000000, "label": "LitePlay"}},
			"mounted": true, "running": true, "ip": "192.168.1.2", "network": "192.168.1.0/24", "share": "whole", "mode": "full", "password": true, "version": 1301})
		return resp, nil
	}
	ts := httptest.NewUnstartedServer(p)
	p.host = ts.Listener.Addr().String()
	ts.StartTLS()
	defer ts.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "verify-panel.cjs")
	cmd.Env = append(os.Environ(), "LITEPLAY_TEST_SERVER="+ts.URL)
	creds, link, err := relay.Generate("203.0.113.5")
	check(t, err)
	path := filepath.Join(t.TempDir(), "test.lpr")
	check(t, putPrivate(path, link))
	cmd.Env = append(cmd.Env, "LITEPLAY_TEST_BINDING="+path)
	relayDir := t.TempDir()
	cfg, _ := json.Marshal(remoteConfig{link, true, 10})
	check(t, os.WriteFile(filepath.Join(relayDir, "remote.json"), cfg, 0600))
	key, _ := json.Marshal(creds.Identity)
	check(t, os.WriteFile(filepath.Join(relayDir, "remote-key.json"), key, 0600))
	m.relayDir = relayDir
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser %v %s", err, b)
	}
}
