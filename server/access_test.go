package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type credential struct {
	ID    int64  `json:"device_id"`
	Token string `json:"token"`
}

func TestPairedHTTPStream(t *testing.T) {
	s, _, _ := fixture(t)
	a := newAccess(s)
	live := httptest.NewServer(a)
	defer live.Close()
	client := live.Client()
	client.Timeout = 5 * time.Second
	code, err := a.issue()
	check(t, err)
	body := fmt.Sprintf(`{"code":%q,"name":"test"}`, code)
	response, err := client.Post(live.URL+"/pair", "application/json", strings.NewReader(body))
	check(t, err)
	defer response.Body.Close()
	if response.StatusCode != 201 {
		t.Fatal(response.StatusCode)
	}
	var c credential
	check(t, json.NewDecoder(response.Body).Decode(&c))
	roundTrip := func(method, path string, want int) []byte {
		t.Helper()
		r, err := http.NewRequest(method, live.URL+path, nil)
		check(t, err)
		r.Header.Set("Authorization", "Bearer "+c.Token)
		if strings.HasPrefix(path, "/stream/") {
			r.Header.Set("Range", "bytes=2-5")
		}
		res, err := client.Do(r)
		check(t, err)
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatal(res.StatusCode)
		}
		b, err := io.ReadAll(res.Body)
		check(t, err)
		return b
	}
	var dir struct{ Items []item }
	check(t, json.Unmarshal(roundTrip("GET", "/folders", 200), &dir))
	if len(dir.Items) != 1 {
		t.Fatal("目录数量不匹配")
	}
	stream := "/stream/" + dir.Items[0].ID
	if len(roundTrip("HEAD", stream, 206)) != 0 || string(roundTrip("GET", stream, 206)) != "2345" {
		t.Fatal("Range 不匹配")
	}
	if !a.revoke(c.ID) {
		t.Fatal("撤销失败")
	}
	roundTrip("GET", stream, 401)
}

func accessRequest(h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func pairDevice(t *testing.T, a *access) credential {
	t.Helper()
	code, err := a.issue()
	check(t, err)
	body := fmt.Sprintf(`{"name":"客厅电视","code":%q}`, code)
	w := accessRequest(a, "POST", "/pair", "", body)
	if w.Code != 201 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Code)
	}
	var c credential
	check(t, json.Unmarshal(w.Body.Bytes(), &c))
	if c.ID == 0 || len(c.Token) != 43 {
		t.Fatal("invalid credential")
	}
	if accessRequest(a, "POST", "/pair", "", body).Code != 401 {
		t.Fatal("reused code")
	}
	return c
}

func TestGuardedAPI(t *testing.T) {
	s, media, data := fixture(t)
	id := folders(t, s, "")[0].ID
	a := newAccess(s)
	for _, v := range []struct{ method, path string }{
		{"GET", "/health"}, {"GET", "/folders"}, {"GET", "/stream/" + id}, {"HEAD", "/stream/" + id},
		{"GET", "/progress/" + id}, {"PUT", "/progress/" + id}, {"GET", "/continue"},
	} {
		if w := accessRequest(a, v.method, v.path, "", ""); w.Code != 401 || strings.Contains(w.Body.String(), episode) {
			t.Fatal(v)
		}
	}
	c := pairDevice(t, a)
	other := pairDevice(t, a)
	var digest []byte
	check(t, s.db.QueryRow("SELECT digest FROM devices WHERE id=?", c.ID).Scan(&digest))
	if len(digest) != 32 || bytes.Contains(digest, []byte(c.Token)) {
		t.Fatal("credential storage")
	}
	if accessRequest(a, "GET", "/folders?token="+c.Token, "", "").Code != 401 {
		t.Fatal("query authentication")
	}
	r := httptest.NewRequest("GET", "/stream/"+id, nil)
	r.Header.Set("Range", "bytes=1-3")
	r.Header.Set("Authorization", "Bearer "+c.Token)
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != 206 || w.Body.String() != "123" {
		t.Fatal(w.Code)
	}
	p := "/progress/" + id
	put := func(a *access, token string) int {
		return accessRequest(a, "PUT", p, token, `{"position_ms":1395000,"duration_ms":3150000,"expected_revision":0}`).Code
	}
	if put(a, c.Token) != 200 || put(a, other.Token) != 409 {
		t.Fatal("cross device conflict")
	}
	record := accessRequest(a, "GET", p, other.Token, "")
	if record.Code != 200 || !strings.Contains(record.Body.String(), "1395000") {
		t.Fatal("progress not shared")
	}
	check(t, s.db.Close())
	s = startTest(t, media, data)
	a = newAccess(s)
	if accessRequest(a, "GET", "/continue", c.Token, "").Code != 200 {
		t.Fatal("device not persistent")
	}
	_, stop, err := a.authorize(r)
	check(t, err)
	var out bytes.Buffer
	a.console(strings.NewReader(fmt.Sprintf("devices\nrevoke %d\n", c.ID)), &out)
	if !strings.Contains(out.String(), "客厅电视") || strings.Contains(out.String(), c.Token) {
		t.Fatal("device list")
	}
	writer := guardedWriter{httptest.NewRecorder(), stop}
	if n, err := writer.Write([]byte("x")); err == nil || n != 0 {
		t.Fatal("stream continued")
	}
	if put(a, c.Token) != 401 || accessRequest(a, "GET", "/stream/"+id, c.Token, "").Code != 401 {
		t.Fatal("revoked token accepted")
	}
	if accessRequest(a, "GET", "/folders", other.Token, "").Code != 200 {
		t.Fatal("wrong device revoked")
	}
	check(t, s.db.Close())
	if accessRequest(newAccess(startTest(t, media, data)), "GET", "/continue", c.Token, "").Code != 401 {
		t.Fatal("revocation lost")
	}
}

func TestCodeLimits(t *testing.T) {
	s, _, _ := fixture(t)
	a := newAccess(s)
	now := time.Now()
	a.now = func() time.Time { return now }
	code, err := a.issue()
	check(t, err)
	now = now.Add(codeTTL)
	if _, _, status := a.exchange("手机", code); status != 401 {
		t.Fatal("expired code accepted")
	}
	code, err = a.issue()
	check(t, err)
	for range guesses {
		if _, _, status := a.exchange("手机", "invalid"); status != 401 {
			t.Fatal(status)
		}
	}
	if _, _, status := a.exchange("手机", code); status != 429 {
		t.Fatal("limit not enforced")
	}
	code, err = a.issue()
	check(t, err)
	replies := make(chan int, 10)
	for range 10 {
		go func() { _, _, status := a.exchange("手机", code); replies <- status }()
	}
	count := 0
	for range 10 {
		if <-replies == 201 {
			count++
		}
	}
	if count != 1 {
		t.Fatal("code consumed more than once")
	}
}

func TestLocalBoundary(t *testing.T) {
	for _, ip := range []string{"", "0.0.0.0", "localhost", "127.0.0.1", "::", "8.8.8.8", "192.168.1.2:8080", "172.32.2.3"} {
		if _, err := lanAddress(ip); err == nil {
			t.Fatal(ip)
		}
	}
	for _, ip := range []string{"192.168.0.2", "10.0.0.2", "172.16.0.2"} {
		if addr, err := lanAddress(ip); err != nil || addr != ip+":8080" {
			t.Fatal(ip)
		}
	}
	s, _, _ := fixture(t)
	if accessRequest(localOnly(s), "GET", "http://127.0.0.1:8080/health", "", "").Code != 200 {
		t.Fatal("local unavailable")
	}
	if accessRequest(localOnly(s), "GET", "http://example.net:8080/health", "", "").Code != 403 {
		t.Fatal("host check")
	}
	r := httptest.NewRequest("GET", "http://127.0.0.1:8080/health", nil)
	r.Header.Set("Origin", "https://example.net")
	w := httptest.NewRecorder()
	localOnly(s).ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("foreign origin")
	}
}
