package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const sample = "0123456789abcdef"
const episode = "第 2 集.MKV"

func startTest(t *testing.T, media, data string) *server {
	t.Helper()
	s, err := newServer(media, data)
	check(t, err)
	t.Cleanup(func() { s.db.Close() })
	return s
}

func fixture(t *testing.T) (*server, string, string) {
	t.Helper()
	media, data := t.TempDir(), filepath.Join(t.TempDir(), "状态 #1")
	check(t, os.WriteFile(filepath.Join(media, episode), []byte(sample), 0600))
	return startTest(t, media, data), media, data
}

func request(t *testing.T, s *server, method, path, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	if w.Code != status {
		t.Fatalf("%s %s: got %d, expected %d: %s", method, path, w.Code, status, w.Body)
	}
	if status >= 400 {
		var problem struct{ Error string }
		check(t, json.Unmarshal(w.Body.Bytes(), &problem))
		if problem.Error == "" || strings.Contains(w.Body.String(), filepath.Base(s.media)) {
			t.Fatal(w.Body)
		}
	}
	return w
}

func get[T any](t *testing.T, s *server, path string) T {
	t.Helper()
	var v T
	check(t, json.Unmarshal(request(t, s, "GET", path, "", 200).Body.Bytes(), &v))
	return v
}

func folders(t *testing.T, s *server, id string) []item {
	t.Helper()
	path := "/folders"
	if id != "" {
		path += "?id=" + id
	}
	return get[struct{ Items []item }](t, s, path).Items
}

func TestFoldersAndStream(t *testing.T) {
	s, media, _ := fixture(t)
	child := filepath.Join(media, "剧集 一")
	check(t, os.Mkdir(child, 0700))
	check(t, os.WriteFile(filepath.Join(child, "电影.mp4"), []byte("movie"), 0600))
	list := folders(t, s, "")
	if len(list) != 2 || list[0].Kind != "folder" || list[1].Name != episode || list[1].Size != int64(len(sample)) {
		t.Fatal(list)
	}
	sub := folders(t, s, list[0].ID)
	if len(sub) != 1 || sub[0].Name != "电影.mp4" {
		t.Fatal(sub)
	}
	if request(t, s, "GET", "/stream/"+sub[0].ID, "", 200).Header().Get("Content-Type") != "video/mp4" {
		t.Fatal("mp4 MIME")
	}
	for _, p := range []string{"/folders?id=..%2Foutside", "/folders?id=C%3A%5C", "/folders?id=unknown", "/folders?id=" + list[1].ID,
		"/stream/" + list[0].ID, "/stream/%2e%2e%2fsecret", "/stream/unknown", "/progress/unknown", "/progress/" + list[0].ID} {
		request(t, s, "GET", p, "", 404)
	}
	request(t, s, "GET", "/folders?path=../", "", 400)
	for _, tc := range []struct {
		method, span       string
		status             int
		body, contentRange string
		length             int
	}{
		{"GET", "", 200, sample, "", 16},
		{"HEAD", "", 200, "", "", 16},
		{"GET", "bytes=0-3", 206, "0123", "bytes 0-3/16", 4},
		{"GET", "bytes=-3", 206, "def", "bytes 13-15/16", 3},
		{"GET", "bytes=10-", 206, "abcdef", "bytes 10-15/16", 6},
		{"HEAD", "bytes=1-2", 206, "", "bytes 1-2/16", 2},
		{"GET", "bytes=16-", 416, "", "bytes */16", 0},
	} {
		req := httptest.NewRequest(tc.method, "/stream/"+list[1].ID, nil)
		if tc.span != "" {
			req.Header.Set("Range", tc.span)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		h := w.Header()
		if w.Code != tc.status || h.Get("Content-Range") != tc.contentRange {
			t.Fatalf("%+v: %d %v", tc, w.Code, h)
		}
		if tc.status == 416 {
			if !json.Valid(w.Body.Bytes()) || !strings.Contains(w.Body.String(), `"error"`) {
				t.Fatal(w.Body)
			}
			continue
		}
		if w.Body.String() != tc.body || h.Get("Content-Type") != "video/x-matroska" || h.Get("Content-Length") != strconv.Itoa(tc.length) || h.Get("Accept-Ranges") != "bytes" {
			t.Fatalf("%+v: %v %s", tc, h, w.Body)
		}
	}
	after, err := os.ReadFile(filepath.Join(media, episode))
	check(t, err)
	if !bytes.Equal(after, []byte(sample)) {
		t.Fatal("source changed")
	}
}

func TestLargeRange(t *testing.T) {
	s, media, _ := fixture(t)
	f, err := os.Create(filepath.Join(media, "z.mkv"))
	check(t, err)
	defer f.Close()
	sparse(t, f)
	const offset = int64(5<<30) + 173
	_, err = f.WriteAt([]byte(sample), offset)
	check(t, err)
	check(t, f.Close())
	list := folders(t, s, "")
	var video item
	for _, v := range list {
		if v.Name == "z.mkv" {
			video = v
		}
	}
	if video.Size != offset+16 {
		t.Fatal(video)
	}
	req := httptest.NewRequest("GET", "/stream/"+video.ID, nil)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset+4, offset+8))
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	if w.Code != 206 || w.Body.String() != "45678" || w.Header().Get("Content-Length") != "5" {
		t.Fatal(w.Code, w.Body)
	}
}

func TestReplacedVideo(t *testing.T) {
	s, media, _ := fixture(t)
	id := folders(t, s, "")[0].ID
	save(t, s, id, 1, 10, 0)
	path := filepath.Join(media, episode)
	info, err := os.Stat(path)
	check(t, err)
	check(t, os.Rename(path, path+".old"))
	check(t, os.WriteFile(path, []byte(strings.Repeat("x", len(sample))), 0600))
	check(t, os.Chtimes(path, time.Now(), info.ModTime()))
	request(t, s, "GET", "/stream/"+id, "", 404)
	newID := folders(t, s, "")[0].ID
	if newID == id || get[progress](t, s, "/progress/"+newID).Revision != 0 || len(recent(t, s)) != 0 {
		t.Fatal("reused stale record")
	}
	request(t, s, "GET", "/progress/"+id, "", 404)
}

func save(t *testing.T, s *server, id string, pos, dur, rev int) progress {
	t.Helper()
	body := fmt.Sprintf(`{"position_ms":%d,"duration_ms":%d,"expected_revision":%d}`, pos, dur, rev)
	var p progress
	check(t, json.Unmarshal(request(t, s, "PUT", "/progress/"+id, body, 200).Body.Bytes(), &p))
	return p
}

func recent(t *testing.T, s *server) []progress {
	return get[struct{ Items []progress }](t, s, "/continue").Items
}

func TestProgress(t *testing.T) {
	s, media, data := fixture(t)
	id := folders(t, s, "")[0].ID
	path := "/progress/" + id
	if p := get[progress](t, s, path); p.Position != 0 || p.Revision != 0 {
		t.Fatal(p)
	}
	for _, body := range []string{
		`{}`, `{"position_ms":0,"duration_ms":1}`,
		`{"position_ms":-1,"duration_ms":100,"expected_revision":0}`,
		`{"position_ms":0,"duration_ms":0,"expected_revision":0}`,
		`{"position_ms":2,"duration_ms":1,"expected_revision":0}`,
		`{"position_ms":1,"duration_ms":1,"expected_revision":-1}`,
		`{"position_ms":0,"duration_ms":1,"expected_revision":0} {}`,
	} {
		request(t, s, "PUT", path, body, 400)
	}
	first := save(t, s, id, 1395000, 3150000, 0)
	if first.Position != 1395000 || first.Duration != 3150000 || first.Revision != 1 {
		t.Fatal(first)
	}
	check(t, s.db.Close())
	s = startTest(t, media, data)
	if folders(t, s, "")[0].ID != id || get[progress](t, s, path) != first {
		t.Fatal("restart failed")
	}
	conflict := request(t, s, "PUT", path, `{"position_ms":2,"duration_ms":100,"expected_revision":0}`, 409)
	var msg struct{ Current progress }
	check(t, json.Unmarshal(conflict.Body.Bytes(), &msg))
	if msg.Current != first || get[progress](t, s, path) != first {
		t.Fatal(msg)
	}
	if p := save(t, s, id, 10, 100, 1); p.Position != 10 || p.Revision != 2 {
		t.Fatal(p)
	}
	check(t, os.WriteFile(filepath.Join(media, "第 10 集.mkv"), []byte("b"), 0600))
	second := folders(t, s, "")[1].ID
	save(t, s, second, 0, 100, 0)
	if len(recent(t, s)) != 1 {
		t.Fatal("unstarted visible")
	}
	save(t, s, second, 94, 100, 1)
	items := recent(t, s)
	if len(items) != 2 || items[0].ID != second || items[1].Name != episode || items[0].Updated <= items[1].Updated {
		t.Fatal(items)
	}
	if !save(t, s, second, 95, 100, 2).Completed || len(recent(t, s)) != 1 {
		t.Fatal("threshold")
	}
}

func TestConcurrentUpdates(t *testing.T) {
	s, _, _ := fixture(t)
	id := folders(t, s, "")[0].ID
	results := make(chan int, 8)
	for range 8 {
		go func() {
			r := httptest.NewRequest("PUT", "/progress/"+id, strings.NewReader(`{"position_ms":5,"duration_ms":10,"expected_revision":0}`))
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			results <- w.Code
		}()
	}
	counts := map[int]int{}
	for range 8 {
		counts[<-results]++
	}
	if counts[http.StatusOK] != 1 || counts[http.StatusConflict] != 7 {
		t.Fatal(counts)
	}
}

func TestOffline(t *testing.T) {
	s, media, data := fixture(t)
	id := folders(t, s, "")[0].ID
	saved := save(t, s, id, 1395000, 3150000, 0)
	gone := media + ".offline"
	check(t, os.Rename(media, gone))
	t.Cleanup(func() { os.Rename(gone, media) })
	check(t, s.db.Close())
	s = startTest(t, media, data)
	if get[map[string]any](t, s, "/health")["media_available"] != false {
		t.Fatal("expected offline")
	}
	request(t, s, "GET", "/folders", "", 503)
	request(t, s, "GET", "/stream/"+id, "", 503)
	request(t, s, "GET", "/stream/unknown", "", 404)
	if get[progress](t, s, "/progress/"+id) != saved || len(recent(t, s)) != 1 {
		t.Fatal("lost offline progress")
	}
	check(t, os.Mkdir(media, 0700))
	if get[map[string]any](t, s, "/health")["media_available"] != true || len(folders(t, s, "")) != 0 {
		t.Fatal("empty library")
	}
	check(t, os.Remove(media))
	check(t, os.Rename(gone, media))
	if folders(t, s, "")[0].ID != id || get[progress](t, s, "/progress/"+id) != saved {
		t.Fatal("reconnect failed")
	}
	request(t, s, "GET", "/stream/"+id, "", 200)
}
