package main

import (
	"fmt"
	"golang.org/x/sys/unix"
	"liteplay/server/internal/movesink"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVaultLinux(t *testing.T) {
	s, q, _ := encodeFixture(t)
	a := newAccess(s)
	m, err := newMoveService(s.media, t.TempDir(), "volume-test00000000000000000001", "test", "")
	check(t, err)
	defer m.close()
	valid := func() bool { return true }
	m.sink.SetMountProbe(valid)
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	check(t, err)
	conn := func(fd int) net.Conn {
		f := os.NewFile(uintptr(fd), "ipc")
		defer f.Close()
		c, err := net.FileConn(f)
		check(t, err)
		return c
	}
	proxy := newMoveProxy(conn(fds[0]), "", nil)
	helper := conn(fds[1])
	done := make(chan struct{})
	go func() { defer close(done); _ = serveMoveBridge(helper, m, valid) }()
	defer func() { proxy.close(); <-done }()
	s.vault = proxy.vault
	if q.free() <= 0 {
		t.Fatal("no disk")
	}
	token := strings.Repeat("f", 32)
	out, _, err := q.disk("create", token)
	check(t, err)
	_, err = out.Write([]byte("mock"))
	check(t, err)
	check(t, out.Close())
	if _, _, err = q.disk("create", token); err == nil {
		t.Fatal("overwrite")
	}
	src, _, err := q.disk("open", token)
	check(t, err)
	buf := make([]byte, 4)
	_, err = src.Read(buf)
	check(t, err)
	src.Close()
	if string(buf) != "mock" {
		t.Fatal("fd read")
	}
	if _, _, err = q.disk("remove", "../demo"); err == nil {
		t.Fatal("traversal")
	}
	_, _, err = q.disk("remove", token)
	check(t, err)
	video := filepath.Join(s.media, "test.mp4")
	check(t, os.WriteFile(video, []byte("original"), 0600))
	dev, auth, _ := a.issueDevice("PC")
	cookie := adminLogin(t, a)
	admin := func(action, key string) int {
		return adminCall(t, a, "POST", "recycle", fmt.Sprintf(`{"trash":{"action":"%s","device":%d,"token":"%s"}}`, action, dev, key), cookie).Code
	}
	list := folders(t, s, "")
	if len(list) != 1 {
		t.Fatal("private files were listed")
	}
	id := list[0].ID
	remove := func() int { return moveCall(a, "PUT", "/trash/"+id, `{"video":"`+id+`"}`, auth, nil).Code }
	if remove() != 403 || admin("grant", "") != 200 {
		t.Fatal("permissions")
	}
	if moveCall(a, "GET", "/folders", "", auth, nil).Header().Get("X-LitePlay-Trash") != "7" {
		t.Fatal("grant")
	}
	if moveCall(a, "PUT", "/trash/"+id, `{"video":"other"}`, auth, nil).Code != 400 {
		t.Fatal("bad confirm")
	}
	if code := remove(); code != 200 {
		t.Fatalf("trash %d", code)
	}
	if len(folders(t, s, "")) != 0 {
		t.Fatal("trashed item still visible")
	}
	var key string
	check(t, s.db.QueryRow("SELECT token FROM recycle").Scan(&key))
	check(t, os.WriteFile(video, []byte("do not overwrite"), 0600))
	if admin("restore", key) != 409 {
		t.Fatal("overwrote duplicate")
	}
	check(t, os.Remove(video))
	if admin("restore", key) != 200 {
		t.Fatal("restore")
	}
	data, err := os.ReadFile(video)
	check(t, err)
	if string(data) != "original" || folders(t, s, "")[0].ID != id {
		t.Fatal("wrong file")
	}
	check(t, os.Link(video, filepath.Join(s.media, "link.mp4")))
	if remove() != 423 {
		t.Fatal("accepted hardlink")
	}
	check(t, os.Remove(filepath.Join(s.media, "link.mp4")))
	if remove() != 200 {
		t.Fatal("second trash")
	}
	check(t, s.db.QueryRow("SELECT token FROM recycle").Scan(&key))
	pending := filepath.Join(s.media, movesink.StagingName, "trash-"+key+".bin")
	s.sweepTrash(t.Context(), time.Now().Add(6*24*time.Hour))
	if _, err = os.Stat(pending); err != nil {
		t.Fatal("expired early")
	}
	s.vault = nil
	s.sweepTrash(t.Context(), time.Now().Add(8*24*time.Hour))
	if _, err = os.Stat(pending); err != nil {
		t.Fatal("offline purge")
	}
	s.vault = proxy.vault
	check(t, os.WriteFile(pending, []byte("changed file"), 0600))
	s.sweepTrash(t.Context(), time.Now().Add(8*24*time.Hour))
	if _, err = os.Stat(pending); err != nil {
		t.Fatal("purged changed file")
	}
	check(t, os.WriteFile(pending, []byte("original"), 0600))
	var stamp int64
	check(t, s.db.QueryRow("SELECT stamp FROM recycle WHERE token=?", key).Scan(&stamp))
	check(t, os.Chtimes(pending, time.Now(), time.Unix(0, stamp)))
	s.sweepTrash(t.Context(), time.Now().Add(8*24*time.Hour))
	if _, err = os.Stat(pending); !os.IsNotExist(err) {
		t.Fatal("expiry")
	}
	if admin("deny", "") != 200 || s.canTrash(dev) {
		t.Fatal("revoke")
	}
}
