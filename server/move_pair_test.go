package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"liteplay/server/internal/movehost"
	"liteplay/server/internal/moveproto"
	"liteplay/server/internal/movesource"
	"liteplay/server/internal/movetest"
	"liteplay/server/internal/relay"
)

func TestMovePairCode(t *testing.T) {
	testComputerPair(t, false)
}

func TestUnifiedDesktopPair(t *testing.T) {
	testComputerPair(t, true)
}

func testComputerPair(t *testing.T, desktop bool) {
	a, m, tree := moveFixture(t)
	cookie := adminLogin(t, a)
	creds, link, err := relay.Generate("127.0.0.1")
	check(t, err)
	link.Port = 18083
	l, err := net.Listen("tcp4", link.Address())
	check(t, err)
	defer l.Close()
	go creds.Serve(l)
	dir := t.TempDir()
	id, err := remoteIdentity(dir, link.IP, "127.0.0.2")
	check(t, err)
	pc, rc := net.Pipe()
	proxy := newMoveProxy(pc, dir, func() bool { return false })
	a.move = proxy
	defer proxy.close()
	go serveMoveBridge(rc, m, func() bool { return true })
	proxy.public = &moveproto.Binding{Protocol: moveproto.Version, RelayHost: link.IP, RelayPort: link.Port, Certificate: base64.StdEncoding.EncodeToString(id.DER), Fingerprint: moveproto.Fingerprint(id.DER)}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	stop := make(chan struct{})
	go func() { defer close(stop); a.runRemote(ctx, dir, "127.0.0.2", remoteConfig{link, true, 1}) }()
	defer func() { cancel(); <-stop }()
	eng, err := movesource.New(t.TempDir())
	check(t, err)
	h, err := movehost.NewHost(eng, "user", "owner", "test")
	check(t, err)
	defer h.Close()
	h.PairAddress = link.Address()
	if desktop {
		pending := make(chan movehost.PairInfo, 1)
		granted := make(chan movehost.DesktopGrant, 1)
		go func() {
			g, _ := movehost.WaitDesktop(ctx, link.Address(), func(info movehost.PairInfo) { pending <- info })
			granted <- g
		}()
		var i movehost.PairInfo
		select {
		case i = <-pending:
		case <-granted:
			t.Fatal("desktop connection failed")
		case <-ctx.Done():
			t.Fatal("timeout")
		}
		payload := fmt.Sprintf(`{"pairCode":"%s","alias":"Windows"}`, i.Code)
		if len(i.Code) != 8 || adminCall(t, a, "POST", "move-desktop", payload, nil).Code != 401 {
			t.Fatal("session required")
		}
		if adminCall(t, a, "POST", "move-pair", payload, cookie).Code != 410 {
			t.Fatal("wrong permission domain")
		}
		if adminCall(t, a, "POST", "approve-player", fmt.Sprintf(`{"code":"%s","name":"PC"}`, i.Code), cookie).Code != 410 {
			t.Fatal("read-only approval must not grant upload")
		}
		w := adminCall(t, a, "POST", "move-desktop", payload, cookie)
		var answer map[string]string
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &answer) != nil || len(answer) != 1 || answer["fingerprint"] != i.Fingerprint {
			t.Fatal("approval", w.Code)
		}
		if adminCall(t, a, "POST", "move-desktop", payload, cookie).Code != 410 {
			t.Fatal("code reused")
		}
		g := <-granted
		var player struct{ Token, IP string }
		if json.Unmarshal(g.Player, &player) != nil || player.IP != "127.0.0.2" {
			t.Fatal("missing playback")
		}
		var enrollment string
		check(t, h.StageDesktop(g, func(id string) error { enrollment = id; return nil }))
		if _, err := eng.Dirs("", ""); err == nil {
			t.Fatal("unreviewed device")
		}
		if h.ReviewDesktop(enrollment, "wrong", true) == nil || h.ReviewDesktop("other", i.Fingerprint, false) == nil {
			t.Fatal("review mismatch")
		}
		check(t, h.ReviewDesktop(enrollment, i.Fingerprint, true))
		_, err := eng.Dirs("", "")
		check(t, err)
		caps, err := eng.Capabilities()
		check(t, err)
		src := filepath.Join(tree.SourceA, "demo.mp4")
		movetest.WriteFile(t, src, 37, 51200)
		task, err := eng.Prepare([]string{src}, caps.RootDirID)
		check(t, err)
		check(t, eng.Submit(task))
		_, err = eng.Run(ctx, task, movesource.RunOptions{PollEvery: 20 * time.Millisecond})
		check(t, err)
		if movetest.MustHash(t, src) != movetest.MustHash(t, filepath.Join(tree.Target, "demo.mp4")) {
			t.Fatal("upload mismatch")
		}
		r := httptest.NewRequest("GET", "/folders", nil)
		r.Header.Set("Authorization", "Bearer "+player.Token)
		_, _, err = a.authorize(r)
		check(t, err)
		if h.StageDesktop(g, func(string) error { return nil }) == nil || h.ReviewDesktop(enrollment, i.Fingerprint, false) == nil {
			t.Fatal("overwrote existing binding")
		}
		return
	}
	x, y := net.Pipe()
	defer x.Close()
	check(t, x.SetDeadline(time.Now().Add(50*time.Second)))
	go h.Serve(movehost.NewStreamConn(y, y, y), movehost.Caller{SID: "owner"})
	client := movehost.NewStreamConn(x, x, x)
	ipc := func(op, confirm string) movehost.Response {
		data, err := json.Marshal(movehost.Request{Op: op, Protocol: movehost.ProtocolVersion, RequestID: "one", Confirm: confirm})
		check(t, err)
		check(t, client.WriteFrame(data))
		ans, err := client.ReadFrame()
		check(t, err)
		var resp movehost.Response
		check(t, json.Unmarshal(ans, &resp))
		return resp
	}
	wait := func(state string) *movehost.PairInfo {
		for ctx.Err() == nil {
			p := ipc("pair-status", "").Pair
			if p == nil || p.State == "failed" {
				t.Fatal("pairing failed before " + state)
			}
			if p.State == state {
				return p
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("timeout")
		return nil
	}
	if ipc("pair-start", "").Code != movehost.CodeOK {
		t.Fatal("start")
	}
	i := wait("waiting")
	if len(i.Code) != 8 || i.Fingerprint != proxy.public.Fingerprint {
		t.Fatal("invalid verification details")
	}
	payload := fmt.Sprintf(`{"pairCode":"%s","alias":"Windows"}`, i.Code)
	if w := adminCall(t, a, "POST", "move-pair", payload, nil); w.Code != 401 {
		t.Fatal("unauthenticated")
	}
	if w := adminCall(t, a, "POST", "move-pair", `{"pairCode":"invalid"}`, cookie); w.Code != 410 {
		t.Fatal("wrong code", w.Code)
	}
	if !testing.Short() {
		time.Sleep(26 * time.Second)
	}
	w := adminCall(t, a, "POST", "move-pair", payload, cookie)
	var out map[string]string
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out) != 1 || out["fingerprint"] != i.Fingerprint {
		t.Fatal("approval", w.Code)
	}
	if w := adminCall(t, a, "POST", "move-pair", payload, cookie); w.Code != 410 {
		t.Fatal("replay")
	}
	wait("approved")
	if _, err = eng.Dirs("", ""); err == nil {
		t.Fatal("unconfirmed computer can browse")
	}
	if ipc("pair-confirm", "wrong").Code == movehost.CodeOK {
		t.Fatal("accepted unknown certificate")
	}
	restored, err := movesource.New(eng.Dir)
	check(t, err)
	st, err := restored.LoadBinding()
	check(t, err)
	if !st.NeedsReview || !st.Enrolled {
		t.Fatal("verification not persisted")
	}
	if ipc("pair-confirm", i.Fingerprint).Code != movehost.CodeOK {
		t.Fatal("confirm")
	}
	if ipc("dirs", "").Code != movehost.CodeOK {
		t.Fatal("directories")
	}
	if ipc("pair-start", "").Code == movehost.CodeOK {
		t.Fatal("existing device should not be replaced")
	}
}
