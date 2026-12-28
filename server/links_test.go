package main

import (
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSymlinkEscape(t *testing.T) {
	s, media, _ := fixture(t)
	secret := filepath.Join(t.TempDir(), "outside.mkv")
	check(t, os.WriteFile(secret, []byte("outside"), 0600))
	link := filepath.Join(media, "link.mkv")
	if err := os.Symlink(secret, link); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, errPrivilegeNotHeld) {
			t.Skip("Windows 未授予符号链接权限")
		}
		t.Fatal(err)
	}
	list := folders(t, s, "")
	if len(list) != 1 || list[0].Name != episode {
		t.Fatal(list)
	}
	path := filepath.Join(media, episode)
	check(t, os.Remove(path))
	check(t, os.Symlink(secret, path))
	request(t, s, "GET", "/stream/"+list[0].ID, "", 404)
}

func testLinkDirectory(t *testing.T, makeLink func(string, string) error) {
	s, media, _ := fixture(t)
	original := filepath.Join(media, "子目录")
	outside := t.TempDir()
	check(t, os.Mkdir(original, 0700))
	for _, dir := range []string{original, outside} {
		check(t, os.WriteFile(filepath.Join(dir, "video.mkv"), []byte("video"), 0600))
	}
	id := folders(t, s, "")[0].ID
	video := folders(t, s, id)[0].ID
	check(t, os.Rename(original, original+"-safe"))
	check(t, makeLink(outside, original))
	defer os.Remove(original)
	selectResponse := httptest.NewRecorder()
	s.selectFolder(selectResponse, t.Context(), "子目录")
	if selectResponse.Code != 404 {
		t.Fatal("linked directory selected")
	}
	selectResponse = httptest.NewRecorder()
	s.selectSources(selectResponse, t.Context(), []string{"子目录"})
	if selectResponse.Code != 404 {
		t.Fatal("linked source accepted")
	}
	if scan := s.countVideos(t.Context(), singleScope(".")); scan.Count != 2 {
		t.Fatal("scan followed a link")
	}
	for _, entry := range folders(t, s, "") {
		if entry.Name == "子目录" {
			t.Fatal("linked directory listed")
		}
	}
	request(t, s, "GET", "/folders?id="+id, "", 404)
	request(t, s, "GET", "/stream/"+video, "", 404)
	alias := filepath.Join(outside, "alias")
	check(t, makeLink(media, alias))
	defer os.Remove(alias)
	if unexpected, err := newServer(media, filepath.Join(alias, "db")); err == nil {
		unexpected.db.Close()
		t.Fatal("allowed database inside media")
	}
	if _, err := os.Stat(filepath.Join(media, "db")); !os.IsNotExist(err) {
		t.Fatal("wrote to media")
	}
}
