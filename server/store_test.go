package main

import (
	"errors"
	"path/filepath"
	"testing"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestStore(t *testing.T) {
	db, err := openDB(t.TempDir())
	check(t, err)
	defer db.Close()
	s := &server{db: db, library: "a"}
	check(t, s.loadScope())
	files := []item{{path: filepath.Join("中文", "第 2 集.mkv"), Kind: "video", Size: 8}}
	check(t, s.index(files))
	id := files[0].ID
	pos, dur, rev := int64(1395000), int64(3150000), int64(0)
	u := update{&pos, &dur, &rev}
	saved, err := s.playback(id, &u)
	check(t, err)
	current, err := s.playback(id, &u)
	if !errors.Is(err, errConflict) || current != saved || current.Revision != 1 {
		t.Fatalf("conflict: %+v %v", current, err)
	}
	check(t, s.index(files))
	if files[0].ID != id {
		t.Fatal("unstable ID")
	}
	files[0].Size++
	check(t, s.index(files))
	list, err := s.recent()
	check(t, err)
	if files[0].ID == id || len(list) != 0 {
		t.Fatal("replacement inherited progress")
	}
}
