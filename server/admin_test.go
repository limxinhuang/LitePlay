package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func adminPIN(t *testing.T, a *access) string {
	t.Helper()
	var out strings.Builder
	check(t, a.command([]string{"admin"}, &out))
	pin, _, _ := strings.Cut(strings.Fields(out.String())[1], "，")
	if len(pin) != 8 {
		t.Fatal("pin length")
	}
	return pin
}

func TestAdminBoundary(t *testing.T) {
	s, media, _ := fixture(t)
	a := newAccess(s)
	c := pairDevice(t, a)
	a.host = "192.168.1.9:8080"
	now := time.Now()
	a.now = func() time.Time { return now }
	h := http.Handler(a)
	host := a.host
	var cookie *http.Cookie
	call := func(method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://"+host+"/admin/api/"+path, strings.NewReader(body))
		r.Header.Set("X-LitePlay", "1")
		if method == "POST" {
			r.Header.Set("Origin", "http://"+host)
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s got %d, want %d", path, w.Code, want)
		}
		return w
	}
	login := func(code string, want int) *http.Cookie {
		t.Helper()
		w := call("POST", "login", fmt.Sprintf(`{"code":%q}`, code), want)
		if want != 204 {
			return nil
		}
		c := w.Result().Cookies()[0]
		if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/admin" || c.Name != adminCookie || len(c.Value) != 43 || w.Body.Len() != 0 {
			t.Fatal("admin cookie")
		}
		return c
	}
	cookie = &http.Cookie{Name: browserCookie, Value: c.Token}
	call("GET", "overview", "", 401)
	for _, op := range []string{"rename", "revoke", "pair", "cancel", "logout", "smart", "browse", "select", "sources", "scan", "stop-scan"} {
		call("POST", op, "{}", 401)
	}
	for _, op := range []string{"live", "library"} {
		call("GET", op, "", 401)
	}
	req := httptest.NewRequest("GET", "http://"+host+"/admin/api/overview", nil)
	req.Header.Set("X-LitePlay", "1")
	req.Header.Set("Authorization", "Bearer "+c.Token)
	res := httptest.NewRecorder()
	a.ServeHTTP(res, req)
	if res.Code != 401 {
		t.Fatal("player elevated")
	}
	cookie = nil
	pin := adminPIN(t, a)
	now = now.Add(codeTTL)
	login(pin, 401)
	pin = adminPIN(t, a)
	for range guesses {
		login("wrong", 401)
	}
	login(pin, 429)
	pin = adminPIN(t, a)
	play, err := a.issue()
	check(t, err)
	login(play, 401)
	if _, _, status := a.exchange("test", pin); status != 401 {
		t.Fatal("pin used for playback")
	}
	cookie = login(pin, 204)
	login(pin, 401)
	if _, _, status := a.exchange("test", play); status != 201 {
		t.Fatal("admin changed playback code")
	}
	w := call("GET", "overview", "", 200)
	if w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), "客厅电视") {
		t.Fatal("overview")
	}
	for _, secret := range []string{cookie.Value, c.Token, media, episode, "digest"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Fatal("private data")
		}
	}
	for _, origin := range []string{"", "https://other.invalid"} {
		r := httptest.NewRequest("POST", "http://"+host+"/admin/api/revoke", strings.NewReader(`{"id":1}`))
		r.AddCookie(cookie)
		r.Header.Set("X-LitePlay", "1")
		r.Header.Set("Origin", origin)
		w = httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal("missing or foreign origin accepted")
		}
	}
	call("POST", "rename", `{"id":1,"name":"   "}`, 400)
	call("POST", "rename", `{"id":1,"name":"书房电视"}`, 204)
	if !strings.Contains(call("GET", "overview", "", 200).Body.String(), "书房电视") {
		t.Fatal("rename")
	}
	call("POST", "revoke", `{"id":1}`, 204)
	if accessRequest(a, "GET", "http://"+host+"/health", c.Token, "").Code != 401 {
		t.Fatal("revoke")
	}
	call("POST", "rename", `{"id":1,"name":"new"}`, 404)
	var disk struct {
		Available   bool
		Total, Free uint64
	}
	check(t, json.Unmarshal(call("GET", "storage", "", 200).Body.Bytes(), &disk))
	if !disk.Available || disk.Total == 0 || disk.Free > disk.Total {
		t.Fatal("disk usage")
	}
	call("POST", "sources", `{}`, 400)
	call("POST", "sources", `{"directories":["."]}`, 400)
	call("POST", "sources", `{"directories":[]}`, 204)
	if len(folders(t, s, "")) != 0 {
		t.Fatal("shares not cleared")
	}
	call("POST", "select", `{"directory":"."}`, 204)
	s.selected.Store(&libraryScope{single: ".", paths: []string{"."}, whole: true})
	for _, op := range []string{"select", "browse", "sources"} {
		call("POST", op, `{"directory":"."}`, 403)
	}
	if !strings.Contains(call("GET", "library", "", 200).Body.String(), `"whole_volume":true`) {
		t.Fatal("whole volume mode")
	}
	s.selected.Store(singleScope("."))
	if len(folders(t, s, "")) == 0 {
		t.Fatal("single root not restored")
	}
	check(t, os.Rename(media, media+".off"))
	defer os.Rename(media+".off", media)
	if !strings.Contains(call("GET", "storage", "", 200).Body.String(), `"available":false`) {
		t.Fatal("offline")
	}
	call("GET", "overview", "", 200)
	first := cookie
	cookie = login(adminPIN(t, a), 204)
	second := cookie
	cookie = first
	call("GET", "overview", "", 401)
	cookie = second
	now = now.Add(adminTTL)
	call("GET", "overview", "", 401)
	h = localOnly(http.HandlerFunc(a.localHTTP))
	host = address
	a.host = ""
	call("GET", "overview", "", 401)
	cookie = login(adminPIN(t, a), 204)
	call("GET", "overview", "", 200)
	call("POST", "pair", "{}", 409)
	call("POST", "logout", "{}", 204)
	call("GET", "overview", "", 401)
}

func TestAdminBrowser(t *testing.T) {
	testBrowserMode(t, false)
}

func TestWholeVolumeBrowser(t *testing.T) {
	testBrowserMode(t, true)
}

func testBrowserMode(t *testing.T, whole bool) {
	if os.Getenv("LITEPLAY_BROWSER_TEST") != "1" {
		t.Skip("set LITEPLAY_BROWSER_TEST=1 for Playwright")
	}
	s, media, _ := fixture(t)
	if !whole {
		check(t, s.restrictSharing())
	}
	for i, dir := range []string{"电影", "剧集", "纪录片", "收藏/演唱会"} {
		check(t, os.MkdirAll(filepath.Join(media, dir), 0700))
		file := filepath.Join(media, dir, "sample.mp4")
		check(t, os.WriteFile(file, []byte(sample), 0600))
		check(t, os.Truncate(file, int64(1+i)<<20))
	}
	if whole {
		s.selected.Store(&libraryScope{single: ".", paths: []string{"."}, whole: true})
		s.startScan()
		defer s.scan.stop()
	}
	a := newAccess(s)
	ts := httptest.NewUnstartedServer(a)
	a.host = ts.Listener.Addr().String()
	var testToken string
	for _, name := range []string{"客厅电视", "iPad Air", "我的手机"} {
		code, err := a.issue()
		check(t, err)
		_, token, status := a.exchange(name, code)
		if status != 201 || accessRequest(a, "GET", "http://"+a.host+"/health", token, "").Code != 200 {
			t.Fatal("test device")
		}
		testToken = token
	}
	pin := adminPIN(t, a)
	ts.Start()
	defer ts.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "verify-admin.cjs")
	cmd.Env = append(os.Environ(), "LITEPLAY_TEST_SERVER="+ts.URL, "LITEPLAY_ADMIN_PIN="+pin, "LITEPLAY_TEST_DEVICE="+testToken)
	cmd.Env = append(cmd.Env, fmt.Sprintf("LITEPLAY_WHOLE_TEST=%t", whole))
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser: %v %s", err, strings.NewReplacer(pin, "[hidden]", testToken, "[hidden]").Replace(string(b)))
	}
}
