package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// 真实浏览器测试仍只监听临时回环端口，不依赖家庭局域网。
func TestBrowserPairingUI(t *testing.T) {
	if os.Getenv("LITEPLAY_BROWSER_TEST") != "1" {
		t.Skip("set LITEPLAY_BROWSER_TEST=1 for Playwright")
	}
	media := t.TempDir()
	testVideo(t, media, "第 1 集.mp4", "-an")
	gate := newAccess(startTest(t, media, t.TempDir()))
	ts := httptest.NewUnstartedServer(gate)
	gate.host = ts.Listener.Addr().String()
	code, err := gate.issue()
	check(t, err)
	ts.Start()
	defer ts.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "verify-web.cjs", "--pair")
	cmd.Env = append(os.Environ(), "LITEPLAY_TEST_SERVER="+ts.URL, "LITEPLAY_TEST_CODE="+code)
	in, err := cmd.StdinPipe()
	check(t, err)
	out, err := cmd.StdoutPipe()
	check(t, err)
	cmd.Stderr = os.Stderr
	check(t, cmd.Start())
	msg := make([]byte, 1)
	_, err = out.Read(msg)
	if err != nil || msg[0] != '1' || !gate.revoke(1) {
		cancel()
		cmd.Wait()
		t.Fatal("pair / playback failed")
	}
	in.Close()
	check(t, cmd.Wait())
}

func TestBrowserSession(t *testing.T) {
	s, _, _ := fixture(t)
	id := folders(t, s, "")[0].ID
	gate := newAccess(s)
	gate.host = "192.168.1.8:8080"
	origin := "http://" + gate.host
	code, err := gate.issue()
	check(t, err)
	var cookie *http.Cookie
	call := func(method, path, from, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, origin+path, strings.NewReader(body))
		if from != "" {
			req.Header.Set("Origin", from)
			req.Header.Set("X-LitePlay", "1")
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		req.Header.Set("Range", "bytes=2-5")
		w := httptest.NewRecorder()
		gate.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %d want %d", path, w.Code, status)
		}
		return w
	}
	call("GET", "/", "", "", 200)
	call("GET", "/folders", "", "", 401)
	body := `{"name":"Safari","code":"` + code + `"}`
	call("POST", "/web/pair", "http://other", body, 403)
	call("POST", "/web/pair", "", body, 403)
	w := call("POST", "/web/pair", origin, body, 201)
	cookie = w.Result().Cookies()[0]
	if cookie.SameSite != http.SameSiteStrictMode || !cookie.HttpOnly || cookie.Domain != "" || len(cookie.Value) != 43 || strings.Contains(w.Body.String(), cookie.Value) {
		t.Fatal("browser credential")
	}
	call("GET", "/folders", "", "", 200)
	if call("GET", "/stream/"+id, "", "", 206).Body.String() != "2345" {
		t.Fatal("range")
	}
	call("GET", "/stream/"+id, "http://other", "", 403)
	p := "/progress/" + id
	update := `{"position_ms":1395000,"duration_ms":3150000,"expected_revision":0}`
	call("PUT", p, "", update, 403)
	call("PUT", p, origin, update, 200)
	code, err = gate.issue()
	check(t, err)
	_, token, status := gate.exchange("Android", code)
	if status != 201 {
		t.Fatal(status)
	}
	req := httptest.NewRequest("GET", origin+p, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	gate.ServeHTTP(response, req)
	if response.Code != 200 || !strings.Contains(response.Body.String(), "1395000") {
		t.Fatal("native resume")
	}
	call("PUT", p, origin, update, 409)
	if !gate.revoke(1) {
		t.Fatal("device")
	}
	call("GET", "/stream/"+id, "", "", 401)
	if call("POST", "/web/forget", origin, "", 204).Result().Cookies()[0].MaxAge >= 0 {
		t.Fatal("forget")
	}
}
