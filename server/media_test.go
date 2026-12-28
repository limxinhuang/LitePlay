package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLibrary(t *testing.T) {
	base := t.TempDir()
	media := filepath.Join(base, "中文 目录")
	check(t, os.Mkdir(media, 0700))
	for _, data := range []string{media, base, filepath.Join(media, "nested", "data")} {
		if _, err := newServer(media, data); err == nil {
			t.Fatal("accepted overlapping directories")
		}
	}
	for _, name := range []string{"第 10 集.MKV", "第 2 集.mkv", "cover.jpg"} {
		check(t, os.WriteFile(filepath.Join(media, name), []byte("abc"), 0600))
	}
	root, err := os.OpenRoot(media)
	check(t, err)
	defer root.Close()
	list, err := singleScope(".").readFolder(root, ".")
	check(t, err)
	if len(list) != 2 || list[0].Name != "第 2 集.mkv" || list[1].Name != "第 10 集.MKV" {
		t.Fatal(list)
	}
	for _, path := range []string{base, "..", filepath.Join("..", "outside")} {
		if f, err := openMember(root, path); err == nil {
			f.Close()
			t.Fatal("accepted unsafe path")
		}
	}
}
