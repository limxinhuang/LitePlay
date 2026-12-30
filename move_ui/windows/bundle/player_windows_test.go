package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"liteplay/server/internal/movehost"
	"liteplay/server/internal/movesource"
)

func TestComputerReview(t *testing.T) {
	previous := bundledAddress
	bundledAddress = "127.0.0.1:18083"
	defer func() { bundledAddress = previous }()
	for _, approve := range []bool{true, false} {
		base := t.TempDir()
		e, err := movesource.New(filepath.Join(base, "move"))
		if err != nil {
			t.Fatal(err)
		}
		h, err := movehost.NewHost(e, "user", "test", "test")
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		path := filepath.Join(base, "playback.dpapi")
		p := &playerDevice{host: h, path: path}
		if mode, ok := p.handle("mode", ""); !ok || mode != "desktop" {
			t.Fatal("fresh PC must use combined setup")
		}
		const fp = "test-fingerprint"
		st := movesource.BindingState{Enrolled: true, NeedsReview: true, DeviceID: "test"}
		st.Binding.Fingerprint = fp
		st.Binding.Enrollment = "grant"
		raw, _ := json.Marshal(st)
		if err := os.WriteFile(filepath.Join(e.Dir, "binding.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
		if err := p.save(playerRecord{Pending: fp, Profile: "private", Enrollment: "grant"}); err != nil {
			t.Fatal(err)
		}
		p = &playerDevice{host: h, path: path}
		if v, ok := p.handle("read", ""); !ok || v != "" {
			t.Fatal("unreviewed grant")
		}
		if mode, _ := p.handle("mode", ""); mode != "desktop" {
			t.Fatal("joint review lost on restart")
		}
		if _, ok := p.handle("confirm", "mismatch"); ok {
			t.Fatal("fingerprint mismatch")
		}
		if approve {
			if v, ok := p.handle("confirm", fp); !ok || v != "private" {
				t.Fatal("player unavailable")
			}
			saved, err := e.LoadBinding()
			if err != nil || !saved.Enrolled || saved.NeedsReview {
				t.Fatal("upload not confirmed")
			}
			p = &playerDevice{host: h, path: path}
			if v, ok := p.handle("read", ""); !ok || v != "private" {
				t.Fatal("player not restored")
			}
			if _, ok := p.handle("forget", ""); !ok {
				t.Fatal("forget")
			}
			if mode, _ := p.handle("mode", ""); mode != "player" {
				t.Fatal("existing transfer binding must be kept")
			}
		} else {
			if _, ok := p.handle("forget", ""); !ok {
				t.Fatal("reject")
			}
			if mode, _ := p.handle("mode", ""); mode != "desktop" {
				t.Fatal("rejected grant not removed")
			}
		}
	}
}

func TestPlaybackReview(t *testing.T) {
	path := filepath.Join(t.TempDir(), "playback.dpapi")
	p := &playerDevice{path: path}
	const profile = `{"token":"temporary playback credential"}`
	if err := p.save(playerRecord{Profile: profile, Pending: "test fingerprint"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte("temporary playback credential")) {
		t.Fatal("expected encrypted profile")
	}
	p = &playerDevice{path: path}
	if raw, ok := p.handle("read", ""); !ok || raw != "" {
		t.Fatal("unreviewed profile returned")
	}
	if raw, ok := p.handle("confirm", "wrong"); ok || raw != "" {
		t.Fatal("accepted wrong fingerprint")
	}
	if raw, ok := p.handle("confirm", "test fingerprint"); !ok || raw != profile {
		t.Fatal("review failed")
	}
	p = &playerDevice{path: path}
	if raw, ok := p.handle("read", ""); !ok || raw != profile {
		t.Fatal("lost confirmation")
	}
	if _, ok := p.handle("forget", ""); !ok {
		t.Fatal("forget failed")
	}
	if raw, ok := p.handle("read", ""); !ok || raw != "" {
		t.Fatal("retained profile")
	}
}
