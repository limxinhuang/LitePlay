package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSources(t *testing.T) {
	s, media, data := fixture(t)
	dirs := []string{"movies", "盒子/series", "任意/2026", "另一个/2026"}
	for _, name := range append(slices.Clone(dirs), "movies2", "盒子/隐藏") {
		d := filepath.Join(media, filepath.FromSlash(name))
		check(t, os.MkdirAll(d, 0700))
		check(t, os.WriteFile(filepath.Join(d, "file.mkv"), []byte(sample), 0600))
	}
	old := folders(t, s, "")
	original := old[len(old)-1].ID
	c := pairDevice(t, newAccess(s))
	check(t, s.restrictSharing())
	update := func(names []string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		s.selectSources(w, t.Context(), names)
		if w.Code != want {
			t.Fatalf("select %v got %d want %d", names, w.Code, want)
		}
	}
	if len(folders(t, s, "")) != 0 {
		t.Fatal("unexpected initial shares")
	}
	request(t, s, "GET", "/stream/"+original, "", 404)
	w := httptest.NewRecorder()
	s.selectFolder(w, t.Context(), ".")
	if w.Code != 400 {
		t.Fatal("root allowed")
	}
	for _, invalid := range [][]string{nil, {"."}, {"movies", "movies"}, {"盒子/series", "盒子"}, {"movies", "../bad"}, {"/bad"}, {"盒子//series"}} {
		update(invalid, 400)
	}
	update([]string{"movies", "missing"}, 404)
	if len(folders(t, s, "")) != 0 {
		t.Fatal("partial save")
	}
	update(dirs, 204)
	ids := map[string]string{}
	for _, v := range folders(t, s, "") {
		ids[v.Name] = v.ID
	}
	if len(ids) != 4 || ids["movies"] == "" || ids["series"] == "" || ids["任意/2026"] == "" || ids["另一个/2026"] == "" {
		t.Fatal("wrong entries")
	}
	for _, v := range old {
		if v.Name == "movies2" || v.Name == "盒子" {
			request(t, s, "GET", "/folders?id="+v.ID, "", 404)
		}
	}
	movie := folders(t, s, ids["movies"])[0].ID
	series := folders(t, s, ids["series"])[0].ID
	for _, id := range []string{movie, series} {
		request(t, s, "GET", "/stream/"+id, "", 200)
		request(t, s, "PUT", "/progress/"+id, `{"position_ms":5,"duration_ms":20,"expected_revision":0}`, 200)
	}
	if scan := s.countVideos(t.Context(), s.selected.Load()); scan.Count != 4 || len(scan.Folders) != 4 || scan.Skipped != 0 {
		t.Fatal("wrong stats")
	}
	check(t, s.db.Close())
	s = startTest(t, media, data)
	check(t, s.restrictSharing())
	if len(folders(t, s, "")) != 4 || len(recent(t, s)) != 2 {
		t.Fatal("lost selection")
	}
	update([]string{"盒子/series"}, 204)
	if entries := folders(t, s, ""); len(entries) != 1 || entries[0].ID != ids["series"] {
		t.Fatal("lost grouped root")
	}
	request(t, s, "GET", "/folders?id="+ids["movies"], "", 404)
	for _, prefix := range []string{"/stream/", "/progress/", "/play/"} {
		request(t, s, "GET", prefix+movie, "", 404)
	}
	if r := recent(t, s); len(r) != 1 || r[0].ID != series {
		t.Fatal("removed progress exposed")
	}
	if accessRequest(newAccess(s), "GET", "/stream/"+series, c.Token, "").Code != 200 {
		t.Fatal("lost pairing")
	}
	update(dirs, 204)
	if len(recent(t, s)) != 2 {
		t.Fatal("missing saved progress")
	}
	check(t, os.Rename(filepath.Join(media, "movies"), filepath.Join(media, "moved")))
	if len(folders(t, s, "")) != 3 {
		t.Fatal("partial offline")
	}
	if scan := s.countVideos(t.Context(), s.selected.Load()); scan.Count != 3 || scan.Skipped != 1 {
		t.Fatal("partial scan")
	}
	update([]string{}, 204)
	check(t, s.db.Close())
	s = startTest(t, media, data)
	if len(folders(t, s, "")) != 0 || len(recent(t, s)) != 0 {
		t.Fatal("empty selection failed open")
	}
	request(t, s, "GET", "/stream/"+series, "", 404)
}
