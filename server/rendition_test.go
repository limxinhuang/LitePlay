package main

import (
	"context"
	"encoding/json"
	"fmt"
	"liteplay/server/internal/movesink"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func encodeFixture(t *testing.T) (*server, *renditions, string) {
	t.Helper()
	media, data := t.TempDir(), t.TempDir()
	s, err := newServer(media, data)
	check(t, err)
	t.Cleanup(func() { s.db.Close() })
	q, err := newRenditions(s, data)
	check(t, err)
	s.versions = q
	attachTestDisk(t, s)
	return s, q, data
}
func attachTestDisk(t *testing.T, s *server) {
	disk := t.TempDir()
	s.vault = func(req movesink.VaultRequest) (*os.File, int64, error) {
		file := filepath.Join(disk, req.Token+".mp4")
		const free = 100 * gigabyte
		switch req.Op {
		case "space":
			return nil, free, nil
		case "open":
			f, err := os.Open(file)
			return f, free, err
		case "create":
			f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
			return f, free, err
		case "remove":
			return nil, free, os.Remove(file)
		}
		return nil, 0, os.ErrInvalid
	}
}
func TestRenditionQueue(t *testing.T) {
	s, q, data := encodeFixture(t)
	gate := newAccess(s)
	cookie := adminLogin(t, gate)
	submit := func(body string) int { return adminCall(t, gate, "POST", "transcode", body, cookie).Code }
	if adminCall(t, gate, "GET", "transcode", "", nil).Code != 401 || submit(`{"encode":{"action":"save","config":{"enabled":true,"limit":1}}}`) != 400 {
		t.Fatal("bad admin request")
	}
	cfg := q.Config
	cfg.Enabled = true
	b, _ := json.Marshal(cfg)
	if submit(fmt.Sprintf(`{"encode":{"action":"save","config":%s}}`, b)) != 200 {
		t.Fatal("configure")
	}
	original := filepath.Join(s.media, "sample.mp4")
	check(t, os.WriteFile(original, []byte("original"), 0600))
	check(t, q.scan(t.Context()))
	if len(q.Jobs) != 1 {
		t.Fatal("scan")
	}
	for _, j := range q.Jobs {
		j.State = "encoding"
	}
	check(t, q.save())
	q, err := newRenditions(s, data)
	check(t, err)
	s.versions = q
	if !q.Config.Enabled {
		t.Fatal("not restored")
	}
	for _, j := range q.Jobs {
		if j.State != "queued" {
			t.Fatal("restart")
		}
	}
	if submit(`{"encode":{"action":"pause"}}`) != 200 || !q.Config.Paused {
		t.Fatal("pause")
	}
	if submit(`{"encode":{"action":"resume"}}`) != 200 || q.Config.Paused {
		t.Fatal("resume")
	}
	check(t, q.scan(t.Context()))
	for _, j := range q.Jobs {
		j.State = "ready"
		j.Token = strings.Repeat("a", 32)
		j.Size = 5
		check(t, os.WriteFile(filepath.Join(q.dir, j.Token+".mp4"), []byte("hello"), 0600))
	}
	f, v, err := inspectVideoMust(s, "sample.mp4")
	check(t, err)
	f.Close()
	items := []item{v}
	check(t, s.index(items))
	path := "/stream/" + items[0].ID
	fetch := func(method, url string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, url, nil)
		if method == "GET" {
			r.Header.Set("Range", "bytes=1-3")
		}
		s.ServeHTTP(w, r)
		return w
	}
	head := fetch("HEAD", path)
	token := head.Header().Get("X-LitePlay-Variant")
	if token == "" || head.Header().Get("Content-Length") != "8" {
		t.Fatal("HEAD")
	}
	if w := fetch("GET", path); w.Code != 206 || w.Body.String() != "rig" {
		t.Fatal("original")
	}
	target := path + "?variant=" + token
	if w := fetch("GET", target); w.Code != 206 || w.Body.String() != "ell" || w.Header().Get("ETag") == head.Header().Get("ETag") {
		t.Fatal("copy")
	}
	if fetch("GET", target+"bad").Code != 404 {
		t.Fatal("stale variant")
	}
	if submit(`{"encode":{"action":"clean"}}`) != 409 {
		t.Fatal("cleanup during playback")
	}
	check(t, os.Remove(original))
	check(t, q.scan(t.Context()))
	if len(q.Jobs) != 0 {
		t.Fatal("orphan")
	}
	if _, err := os.Stat(filepath.Join(q.dir, token+".mp4")); !os.IsNotExist(err) {
		t.Fatal("not collected")
	}
}
func inspectVideoMust(s *server, name string) (*os.File, item, error) {
	root, err := s.root()
	if err != nil {
		return nil, item{}, err
	}
	defer root.Close()
	return inspectVideo(root, name)
}
func TestRenditionFFmpeg(t *testing.T) {
	if !toolsReady() {
		t.Skip("ffmpeg missing")
	}
	if testing.Short() {
		t.Skip("integration")
	}
	s, q, _ := encodeFixture(t)
	video := filepath.Join(s.media, "generated.mp4")
	cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=1920x1080:r=24", "-f", "lavfi", "-i", "sine=frequency=500", "-t", "4", "-c:v", "libx264", "-preset", "ultrafast", "-threads", "2", "-crf", "8", "-c:a", "aac", video)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture %v %s", err, output)
	}
	q.Config.Enabled = true
	q.Config.Reserve = 2
	q.rescan = false
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	check(t, q.scan(ctx))
	if !q.one(ctx) {
		t.Fatal("job did not run")
	}
	for _, j := range q.Jobs {
		if j.State != "ready" || j.Height != 1080 || j.Size <= 0 || j.Kbps != 4000 {
			t.Fatalf("%s %s h=%d", j.State, j.Reason, j.Height)
		}
		t.Logf("generated H264, height=%d bytes=%d", j.Height, j.Size)
		if !j.Disk {
			t.Fatal("not on media disk")
		}
		if _, err := os.Stat(filepath.Join(q.dir, j.Token+".mp4")); !os.IsNotExist(err) {
			t.Fatal("copy on system disk")
		}
		out, err := q.openCopy(j)
		check(t, err)
		copyPath := out.Name()
		out.Close()
		decoded := exec.Command("ffmpeg", "-v", "error", "-xerror", "-ss", "2", "-i", copyPath, "-t", "1", "-f", "null", "-")
		if e := decoded.Run(); e != nil {
			t.Fatal("cannot seek and decode copy")
		}
		check(t, os.Rename(copyPath, filepath.Join(s.media, "low.mp4")))
		q.Config.Kbps = 8000
		check(t, q.scan(ctx))
		if !q.one(ctx) {
			t.Fatal("no skip evaluation")
		}
		for _, low := range q.Jobs {
			if low.Name == "low.mp4" && low.State != "skipped" {
				t.Fatal("re-encoded low bitrate")
			}
		}
		break
	}
}

func TestRenditionMigration(t *testing.T) {
	s, q, _ := encodeFixture(t)
	check(t, os.WriteFile(filepath.Join(s.media, "demo.mp4"), []byte("original"), 0600))
	q.Config.Enabled, q.rescan = true, false
	check(t, q.scan(t.Context()))
	if len(q.Jobs) != 1 {
		t.Fatal("missing input")
	}
	for _, j := range q.Jobs {
		j.State, j.Size, j.Token, j.Height = "ready", 4, strings.Repeat("f", 32), 1080
		old := filepath.Join(q.dir, j.Token+".mp4")
		check(t, os.WriteFile(old, []byte("copy"), 0600))
		bridge := s.vault
		s.vault = nil
		if q.free() >= 0 || q.migrate(t.Context(), j, q.Config) == "" {
			t.Fatal("unexpected fallback")
		}
		if _, e := os.Stat(old); e != nil {
			t.Fatal("lost legacy copy")
		}
		s.vault = bridge
		if !q.one(t.Context()) || !j.Disk || q.Pending != "" {
			t.Fatal("migration failed", j.Reason)
		}
		if _, e := os.Stat(old); !os.IsNotExist(e) {
			t.Fatal("old copy retained")
		}
		f, e := q.openCopy(j)
		check(t, e)
		var b [4]byte
		_, e = f.Read(b[:])
		check(t, e)
		f.Close()
		if string(b[:]) != "copy" {
			t.Fatal("bad migration")
		}
		_, _, e = q.disk("remove", j.Token)
		check(t, e)
		src, v, e := inspectVideoMust(s, "demo.mp4")
		check(t, e)
		src.Close()
		w := httptest.NewRecorder()
		q.variant(v, w, httptest.NewRequest("HEAD", "/", nil))
		if j.State != "queued" || w.Header().Get("X-LitePlay-Variant") != "" {
			t.Fatal("stale variant")
		}
	}
}
