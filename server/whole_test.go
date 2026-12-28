package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWholeVolume(t *testing.T) {
	s, media, data := fixture(t)
	for _, dir := range []string{"Media", "Movies", "剧集/第一季", "$RECYCLE.BIN", "System Volume Information", ".Trashes"} {
		d := filepath.Join(media, dir)
		check(t, os.MkdirAll(d, 0700))
		check(t, os.WriteFile(filepath.Join(d, "example.mp4"), []byte(sample), 0600))
	}
	var hidden string
	for _, v := range folders(t, s, "") {
		if v.Name == "$RECYCLE.BIN" {
			hidden = folders(t, s, v.ID)[0].ID
		}
	}
	if hidden == "" {
		t.Fatal("missing fixture")
	}
	original := folders(t, s, "")
	rootID := original[len(original)-1].ID
	request(t, s, "PUT", "/progress/"+rootID, `{"position_ms":5,"duration_ms":20,"expected_revision":0}`, 200)
	check(t, s.saveScope(t.Context(), singleScope("Media")))
	check(t, s.db.Close())
	s = startTest(t, media, data)
	scope := &libraryScope{single: ".", paths: []string{"."}, whole: true}
	s.selected.Store(scope)
	if !s.startScan() {
		t.Fatal("scan failed to start")
	}
	defer s.scan.stop()
	for limit := time.Now().Add(5 * time.Second); ; {
		s.scan.mu.Lock()
		scan := s.scan.result
		s.scan.mu.Unlock()
		if scan.Status == "done" {
			if scan.Count != 4 || len(scan.Folders) != 4 {
				t.Fatalf("unexpected count %d", scan.Count)
			}
			break
		}
		if time.Now().After(limit) {
			t.Fatal("scan timeout")
		}
		time.Sleep(5 * time.Millisecond)
	}
	list := folders(t, s, "")
	if len(list) != 4 || list[3].ID != rootID || len(recent(t, s)) != 1 {
		t.Fatal("scope or progress")
	}
	request(t, s, "GET", "/stream/"+hidden, "", 404)
	request(t, s, "GET", "/stream/"+rootID, "", 200)
	check(t, os.WriteFile(filepath.Join(media, "added.mp4"), []byte(sample), 0600))
	if len(folders(t, s, "")) != 5 {
		t.Fatal("new file missing")
	}
	check(t, s.db.Close())
	s = startTest(t, media, data)
	if s.selected.Load().single != "Media" || len(folders(t, s, "")) != 1 {
		t.Fatal("previous selection overwritten")
	}
}

func TestVolumeLibraryIsolation(t *testing.T) {
	old, media, data := fixture(t)
	oldID := folders(t, old, "")[0].ID
	check(t, old.db.Close())
	open := func(uuid string) *server {
		s, err := newLibraryServer(media, data, uuid)
		check(t, err)
		t.Cleanup(func() { s.db.Close() })
		return s
	}
	first := open("1234-ABCD")
	id := folders(t, first, "")[0].ID
	request(t, first, "PUT", "/progress/"+id, `{"position_ms":5,"duration_ms":20,"expected_revision":0}`, 200)
	_, err := first.db.Exec("INSERT INTO devices (library,name,digest,created_at) VALUES(?,?,randomblob(32),1)", first.library, "TV")
	check(t, err)
	other := open("1234-0000")
	if id == oldID || folders(t, other, "")[0].ID == id || len(recent(t, other)) != 0 {
		t.Fatal("media or progress leaked between volumes")
	}
	request(t, other, "GET", "/stream/"+id, "", 404)
	devices, err := newAccess(other).devices()
	check(t, err)
	if len(devices) != 0 {
		t.Fatal("pairing leaked between volumes")
	}
	again := open("1234-abcd")
	devices, err = newAccess(again).devices()
	check(t, err)
	if len(devices) != 1 || len(recent(t, again)) != 1 || folders(t, again, "")[0].ID != id {
		t.Fatal("lost pairing or progress on return")
	}
	if folders(t, open(""), "")[0].ID != oldID {
		t.Fatal("legacy library changed")
	}
}
