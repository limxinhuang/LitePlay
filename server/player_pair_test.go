package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"liteplay/server/internal/movehost"
	"liteplay/server/internal/relay"
)

func TestDesktopPlaybackPair(t *testing.T) {
	a, _, _ := moveFixture(t)
	a.move = nil // Playback must work without a writable receiver.
	cookie := adminLogin(t, a)
	creds, link, err := relay.Generate("127.0.0.1")
	check(t, err)
	link.Port = 18083
	l, err := net.Listen("tcp4", link.Address())
	check(t, err)
	defer l.Close()
	go creds.Serve(l)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	done := make(chan struct{})
	dir := t.TempDir()
	go func() { defer close(done); a.runRemote(ctx, dir, "127.0.0.2", remoteConfig{link, true, 1}) }()
	defer func() { cancel(); <-done }()
	for a.route.Load() == nil && ctx.Err() == nil {
		time.Sleep(20 * time.Millisecond)
	}
	ready := make(chan movehost.PairInfo, 1)
	result := make(chan []byte, 1)
	go func() {
		b, _ := movehost.WaitPlayer(ctx, link.Address(), func(p movehost.PairInfo) { ready <- p })
		result <- b
	}()
	var info movehost.PairInfo
	select {
	case info = <-ready:
	case <-result:
		t.Fatal("no waiting connection")
	case <-ctx.Done():
		t.Fatal("timeout")
	}
	req := fmt.Sprintf(`{"code":"%s","name":"Windows"}`, info.Code)
	if len(info.Code) != 8 || adminCall(t, a, "POST", "approve-player", req, nil).Code != 401 {
		t.Fatal("session required")
	}
	if adminCall(t, a, "POST", "approve-player", `{"code":"abcdefgh","name":"PC"}`, cookie).Code != 410 {
		t.Fatal("wrong code")
	}
	w := adminCall(t, a, "POST", "approve-player", req, cookie)
	var out map[string]string
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out) != 1 || out["fingerprint"] != info.Fingerprint {
		t.Fatal("approval", w.Code)
	}
	if adminCall(t, a, "POST", "approve-player", req, cookie).Code != 410 {
		t.Fatal("replay")
	}
	var profile struct{ Token, IP string }
	if json.Unmarshal(<-result, &profile) != nil || profile.IP != "127.0.0.2" {
		t.Fatal("profile")
	}
	link.Certificate = a.route.Load().Certificate
	secure, err := link.TLS()
	check(t, err)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: secure}, Timeout: 6 * time.Second}
	defer client.CloseIdleConnections()
	for path, status := range map[string]int{"folders": 200, "admin/api/approve-player": 403, "pair": 403} {
		r, err := http.NewRequest("GET", "https://"+link.Address()+"/"+path, nil)
		check(t, err)
		r.Header.Set("Authorization", "Bearer "+profile.Token)
		res, err := client.Do(r)
		check(t, err)
		res.Body.Close()
		if res.StatusCode != status {
			t.Fatalf("%s: %d", path, res.StatusCode)
		}
	}
}
