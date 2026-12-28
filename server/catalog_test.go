package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCatalogScope(t *testing.T) {
	s, media, data := fixture(t)
	c := pairDevice(t, newAccess(s))
	const name = "家庭_%"
	for _, dir := range []string{name, name + "二"} {
		check(t, os.Mkdir(filepath.Join(media, dir), 0700))
		check(t, os.WriteFile(filepath.Join(media, dir, "sample.mp4"), []byte(sample), 0600))
	}
	dirs := folders(t, s, "")
	original := dirs[2].ID
	inside := folders(t, s, dirs[0].ID)[0].ID
	outside := folders(t, s, dirs[1].ID)[0].ID
	const updateBody = `{"position_ms":5,"duration_ms":20,"expected_revision":0}`
	for _, id := range []string{inside, outside, original} {
		request(t, s, "PUT", "/progress/"+id, updateBody, 200)
	}
	selectDir := func(path string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		s.selectFolder(w, t.Context(), path)
		if w.Code != want {
			t.Fatalf("select returned %d, expected %d", w.Code, want)
		}
	}
	for _, invalid := range []string{"../a", "a/../b", "/", "..", "", "a//b"} {
		selectDir(invalid, 400)
		w := httptest.NewRecorder()
		s.browse(w, invalid)
		if w.Code != 400 {
			t.Fatal("invalid path")
		}
	}
	selectDir(episode, 404)
	selectDir(name, 204)
	verify := func() {
		t.Helper()
		if list := folders(t, s, ""); len(list) != 1 || list[0].ID != inside {
			t.Fatal("scope")
		}
		request(t, s, "GET", "/folders?id="+dirs[1].ID, "", 404)
		for _, id := range []string{original, outside} {
			for _, prefix := range []string{"/stream/", "/progress/", "/play/"} {
				request(t, s, "GET", prefix+id, "", 404)
			}
			request(t, s, "GET", "/hls/"+id+"/0/index.m3u8", "", 404)
			request(t, s, "GET", "/sub/"+id+"/0.vtt", "", 404)
			request(t, s, "PUT", "/progress/"+id, updateBody, 404)
		}
		list, err := s.recent()
		check(t, err)
		if len(list) != 1 || list[0].ID != inside || list[0].Position != 5 {
			t.Fatal("unscoped progress")
		}
		if accessRequest(newAccess(s), "GET", "/stream/"+inside, c.Token, "").Code != 200 {
			t.Fatal("lost pairing")
		}
	}
	verify()
	check(t, s.db.Close())
	s = startTest(t, media, data)
	verify()
	check(t, os.Rename(filepath.Join(media, name), filepath.Join(media, "moved")))
	if get[map[string]any](t, s, "/health")["media_available"] != false {
		t.Fatal("missing selection reported online")
	}
	request(t, s, "GET", "/folders", "", 503)
	selectDir(".", 204)
	if get[map[string]any](t, s, "/health")["media_available"] != true {
		t.Fatal("cannot recover from missing selection")
	}
	list, err := s.recent()
	check(t, err)
	if len(list) != 3 {
		t.Fatal("lost progress")
	}
}

func TestCatalogCount(t *testing.T) {
	s, media, _ := fixture(t)
	check(t, os.MkdirAll(filepath.Join(media, "剧集", "第一季"), 0700))
	for _, name := range []string{"第1集.Mp4", "第2集.mp4", "notes.txt"} {
		check(t, os.WriteFile(filepath.Join(media, "剧集", "第一季", name), []byte(sample), 0600))
	}
	w := httptest.NewRecorder()
	s.beginScan(w)
	if w.Code != 202 {
		t.Fatal("start")
	}
	var data struct{ Scan scanResult }
	for deadline := time.Now().Add(5 * time.Second); ; {
		b, err := json.Marshal(s.catalogStatus())
		check(t, err)
		check(t, json.Unmarshal(b, &data))
		if strings.Contains(string(b), episode) || strings.Contains(string(b), "第1集") {
			t.Fatal("file name returned")
		}
		if data.Scan.Status != "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timeout")
		}
		time.Sleep(5 * time.Millisecond)
	}
	got := data.Scan
	if got.Status != "done" || got.Count != 3 || got.Bytes != 3*int64(len(sample)) || !slices.Equal(got.Formats, []category{{"MP4", 2}, {"MKV", 1}}) || !slices.Equal(got.Folders, []category{{"剧集", 2}, {"", 1}}) {
		t.Fatal("incorrect count")
	}
	var n int
	check(t, s.db.QueryRow("SELECT count(*) FROM media").Scan(&n))
	if n != 0 {
		t.Fatal("scan changed playback index")
	}
	ctx, cancel := context.WithCancel(t.Context())
	s.scan.mu.Lock()
	s.scan.cancel = cancel
	s.scan.mu.Unlock()
	w = httptest.NewRecorder()
	s.beginScan(w)
	if w.Code != 409 {
		t.Fatal("concurrent scan")
	}
	s.scan.stop()
	if ctx.Err() == nil {
		t.Fatal("not cancelled")
	}
}

func TestPlaybackMetrics(t *testing.T) {
	s, _, _ := fixture(t)
	a := newAccess(s)
	now := time.Now()
	a.now = func() time.Time { return now }
	c := pairDevice(t, a)
	id := folders(t, s, "")[0].ID
	url := "/stream/" + id
	accessRequest(a, "HEAD", url, c.Token, "")
	accessRequest(a, "GET", url, "invalid", "")
	accessRequest(a, "GET", "/folders", c.Token, "")
	accessRequest(a, "GET", "/stream/missing", c.Token, "")
	snapshot := func() liveStats { return a.traffic.snapshot(now) }
	if len(snapshot().Active) != 0 {
		t.Fatal("non-video counted")
	}
	for range 2 {
		r := httptest.NewRequest("GET", url, nil)
		r.Header.Set("Authorization", "Bearer "+c.Token)
		r.Header.Set("Range", "bytes=0-4")
		a.ServeHTTP(httptest.NewRecorder(), r)
	}
	if stat := snapshot(); len(stat.Active) != 1 || stat.Active[0] != c.ID || stat.Rate != 2 || stat.History[29] != 10 {
		t.Fatal("range accounting")
	}
	now = now.Add(6 * time.Second)
	if stat := snapshot(); stat.Rate != 0 || stat.History[23] != 10 {
		t.Fatal("window")
	}
	accessRequest(a, "PUT", "/progress/"+id, c.Token, `{"position_ms":5,"duration_ms":20,"expected_revision":0}`)
	now = now.Add(10 * time.Second)
	if stat := snapshot(); len(stat.Active) != 1 || stat.Rate != 0 {
		t.Fatal("heartbeat")
	}
	a.localHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", url, nil))
	if len(snapshot().Active) != 2 {
		t.Fatal("local")
	}
	if !a.revoke(c.ID) || len(snapshot().Active) != 1 {
		t.Fatal("revoke")
	}
	now = now.Add(30 * time.Second)
	if stat := snapshot(); len(stat.Active) != 0 || stat.History != [30]int64{} {
		t.Fatal("expired traffic")
	}
}
