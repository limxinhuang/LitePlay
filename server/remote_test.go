package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"liteplay/server/internal/relay"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type lanTestWriter struct {
	http.ResponseWriter
	bytes *atomic.Int64
}

func (w lanTestWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.bytes.Add(int64(n))
	return n, err
}

func TestDirectBufferedPlayback(t *testing.T) {
	if os.Getenv("LITEPLAY_RELAY_DART") != "1" {
		t.Skip("requires Dart integration")
	}
	media := t.TempDir()
	data := make([]byte, 8<<20)
	for i := range data {
		data[i] = byte(i % 251)
	}
	check(t, os.WriteFile(filepath.Join(media, episode), data, 0600))
	a := newAccess(startTest(t, media, t.TempDir()))
	c := pairDevice(t, a)
	const addr = "127.0.0.2:7099"
	identity, err := relay.NewIdentity(net.ParseIP("127.0.0.2"))
	check(t, err)
	config, err := identity.TLS()
	check(t, err)
	l, err := net.Listen("tcp4", addr)
	check(t, err)
	var calls, sent atomic.Int64
	lan := a.playbackOnly(addr, nil)
	srv := remoteServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/stream/") {
			calls.Add(1)
			w = lanTestWriter{w, &sent}
		}
		lan.ServeHTTP(w, r)
	}))
	defer srv.Close()
	go srv.Serve(tls.NewListener(l, config))
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "dart", "--packages=.dart_tool/package_config.json", "tool/relay_check.dart")
	cmd.Dir = "../client"
	info := remoteInfo{IP: "127.0.0.3", Certificate: identity.DER}
	input, err := json.Marshal(map[string]any{"relay": info, "token": c.Token, "direct": true})
	check(t, err)
	cmd.Stdin = bytes.NewReader(input)
	output, err := cmd.CombinedOutput()
	t.Logf("LAN video GETs %d, bytes written %d", calls.Load(), sent.Load())
	if err != nil {
		t.Fatalf("dart %s", strings.ReplaceAll(string(output), c.Token, "[hidden]"))
	}
	if calls.Load() != 2 || sent.Load() != 512<<10 {
		t.Fatal("expected only two cached ranges on the LAN")
	}
}

func TestRemotePlayback(t *testing.T) {
	s, _, _ := fixture(t)
	a := newAccess(s)
	c := pairDevice(t, a)
	creds, link, err := relay.Generate("127.0.0.1")
	check(t, err)
	if path := os.Getenv("LITEPLAY_CANDIDATE_LINK"); path != "" {
		data, err := os.ReadFile(path)
		check(t, err)
		check(t, json.Unmarshal(data, &link))
		if link.Port != 18083 && link.Port != 18093 {
			t.Fatal("只允许候选端口")
		}
	} else {
		link.Port = 18083
		l, err := net.Listen("tcp4", link.Address())
		check(t, err)
		defer l.Close()
		go creds.Serve(l)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan bool)
	dir := t.TempDir()
	go func() { a.runRemote(ctx, dir, "127.0.0.2", remoteConfig{link, true, 1}); close(done) }()
	defer func() { cancel(); <-done }()
	for i := 0; i < 100 && a.route.Load() == nil; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	info := a.route.Load()
	if info == nil {
		t.Fatal("certificate")
	}
	pin := link
	pin.Certificate = info.Certificate
	tlsConfig, err := pin.TLS()
	check(t, err)
	tr := &http.Transport{TLSClientConfig: tlsConfig}
	defer tr.CloseIdleConnections()
	client := http.Client{Transport: tr, Timeout: 6 * time.Second}
	call := func(method, path, body string, status int) []byte {
		t.Helper()
		req, err := http.NewRequest(method, "https://"+link.Address()+"/"+path, strings.NewReader(body))
		check(t, err)
		req.Header.Set("Authorization", "Bearer "+c.Token)
		if strings.HasPrefix(path, "stream/") {
			req.Header.Set("Range", "bytes=2-5")
		}
		resp, err := client.Do(req)
		check(t, err)
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		check(t, err)
		if status != resp.StatusCode {
			t.Fatalf("status %d, want %d", resp.StatusCode, status)
		}
		return data
	}
	for _, path := range []string{"admin/", "host/status", "remote-info", "pair", "web/pair", "health", "probe", "admin/api/relay-test"} {
		call("GET", path, "", 403)
	}
	call("POST", "pair", "{}", 403)
	var list struct{ Items []item }
	check(t, json.Unmarshal(call("GET", "folders", "", 200), &list))
	id := list.Items[0].ID
	call("HEAD", "stream/"+id, "", 206)
	if string(call("GET", "stream/"+id, "", 206)) != "2345" {
		t.Fatal("range")
	}
	sample := time.Now()
	tr.CloseIdleConnections()
	call("PUT", "progress/"+id, "{\"position_ms\":10,\"duration_ms\":80,\"expected_revision\":0}", 200)
	result := a.measureRelay(ctx)
	t.Logf("Synthetic relay probe %s, %d bytes, %.2f Mbps, first byte %d ms", result.Status, result.Bytes, result.Mbps, result.FirstMS)
	if result.Status != "ok" || result.Mbps <= 0 || result.Bytes != probeSize || a.measureRelay(ctx).Status != "wait" {
		t.Fatal("probe or cooldown")
	}
	info.meter.Lock()
	charged := info.meter.state.Used
	info.meter.Unlock()
	if charged < probeSize {
		t.Fatal("probe quota")
	}
	if stats := info.meter.window(sample); stats.Requests != 1 || stats.Replaced != 0 || info.meter.traffic.snapshot(sample).Rate != 4.0/5 {
		t.Fatalf("expected only the four media bytes in playback counters: %+v", stats)
	}
	if os.Getenv("LITEPLAY_RELAY_DART") == "1" {
		cmd := exec.CommandContext(ctx, "dart", "--packages=.dart_tool/package_config.json", "tool/relay_check.dart")
		cmd.Dir = "../client"
		data, _ := json.Marshal(map[string]any{"relay": info, "token": c.Token})
		cmd.Stdin = bytes.NewReader(data)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("dart %s", strings.ReplaceAll(string(output), c.Token, "[hidden]"))
		}
		if n := info.meter.window(time.Now()).Requests; n != 3 {
			t.Fatalf("one baseline plus two buffered ranges, got %d", n)
		}
	}
	if !a.revoke(c.ID) {
		t.Fatal("revoke")
	}
	call("GET", "folders", "", 401)
}

func TestRemoteReadOrder(t *testing.T) {
	m := &remoteMeter{}
	const prefix = "abcdefghijklmnopqrstuv."
	first, status := m.beginRead(1, prefix+"2")
	if status != 0 {
		t.Fatal(status)
	}
	for header, want := range map[string]int{prefix + "1": 409, prefix + "2": 409, "junk": 400} {
		if _, got := m.beginRead(1, header); got != want {
			t.Fatal(got)
		}
	}
	if _, got := m.beginRead(2, prefix+"3"); got != 429 {
		t.Fatal(got)
	}
	select {
	case <-first:
		t.Fatal("stale or unauthorized request displaced current range")
	default:
	}
	second, status := m.beginRead(1, prefix+"3")
	if status != 0 {
		t.Fatal(status)
	}
	select {
	case <-first:
	default:
		t.Fatal("old stream not stopped")
	}
	m.end(first)
	m.end(second)
	if _, got := m.beginRead(1, prefix+"2"); got != 409 {
		t.Fatal(got)
	}
	if _, got := m.beginRead(2, prefix+"1"); got != 0 {
		t.Fatal(got)
	}
}

func TestProbeGuards(t *testing.T) {
	a := new(access)
	if a.measureRelay(t.Context()).Status != "disabled" {
		t.Fatal("missing route")
	}
	m := &remoteMeter{limit: probeSize - 1}
	a.route.Store(&remoteInfo{meter: m})
	if a.measureRelay(t.Context()).Status != "quota" {
		t.Fatal("quota")
	}
	stream, _ := m.begin(1)
	if a.measureRelay(t.Context()).Status != "playing" {
		t.Fatal("stream priority")
	}
	m.end(stream)
	m.probe = "Probe test"
	m.limit = probeSize * 2
	m.dir = t.TempDir()
	req := httptest.NewRequest("GET", "/probe", nil)
	req.Header.Set("Authorization", m.probe)
	for _, status := range []int{200, 403} {
		resp := httptest.NewRecorder()
		m.sendProbe(resp, req)
		if resp.Code != status {
			t.Fatal("one use")
		}
	}
	if m.state.Used != probeSize {
		t.Fatal("quota")
	}
}

func TestRemoteIdentityMigration(t *testing.T) {
	dir := t.TempDir()
	first, err := remoteIdentity(dir, "203.0.113.11", "192.168.1.5")
	check(t, err)
	next, err := remoteIdentity(dir, "203.0.113.12", "192.168.1.5")
	check(t, err)
	again, err := remoteIdentity(dir, "203.0.113.12", "192.168.1.5")
	check(t, err)
	if bytes.Equal(first.DER, next.DER) || !bytes.Equal(next.DER, again.DER) {
		t.Fatal("expected one new certificate after changing relay address")
	}
}

func TestRemoteSetup(t *testing.T) {
	p := testPanel(t)
	_, link, err := relay.Generate("203.0.113.6")
	check(t, err)
	body, _ := json.Marshal(remoteConfig{link, true, 10})
	w := httptest.NewRecorder()
	p.remoteSettings(w, httptest.NewRequest("POST", "/", bytes.NewReader(body)), true)
	if w.Code != 200 || strings.Contains(w.Body.String(), "Token") {
		t.Fatal("configuration")
	}
	var cfg remoteConfig
	data, err := os.ReadFile(filepath.Join(filepath.Dir(p.passwordFile), "remote.json"))
	check(t, err)
	check(t, json.Unmarshal(data, &cfg))
	if !cfg.valid() || !cfg.Enabled {
		t.Fatal("save")
	}
	cfg.Link.IP = "127.0.0.1"
	if cfg.valid() {
		t.Fatal("target")
	}
	meter := &remoteMeter{limit: 45, dir: t.TempDir()}
	if !meter.consume(40) || meter.consume(6) {
		t.Fatal("limit")
	}
	old, _ := meter.begin(1)
	if _, ok := meter.begin(2); ok {
		t.Fatal("second device")
	}
	next, ok := meter.begin(1)
	if !ok {
		t.Fatal("seek")
	}
	select {
	case <-old:
	default:
		t.Fatal("stale stream")
	}
	meter.end(old)
	if stats := meter.window(time.Now()); !stats.Active || stats.Requests != 2 || stats.Replaced != 1 {
		t.Fatal("incorrect request counts")
	}
	if meter.window(time.Now().Add(31*time.Second)).Requests != 0 {
		t.Fatal("expired counts")
	}
	meter.end(next)
	if _, ok = meter.begin(2); !ok {
		t.Fatal("release")
	}
}
