package main

import (
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"
)

func TestLinuxVolumeGuard(t *testing.T) {
	s, media, _ := fixture(t)
	for _, value := range []string{"../sda1", "/dev/sda1", "ABCD-1234/", "UUID=ABCD-1234", " "} {
		if s.volume.configure(value) == nil {
			t.Fatal("invalid identifier accepted")
		}
	}
	const uuid = "ABCD-1234"
	for _, value := range []string{"aaaaaaaa-1234-4321-bbbb-9876543210ab", "56AA8912FF789012", uuid} {
		check(t, s.volume.configure(value))
	}
	// 仅模拟 udev 的设备查询，目录句柄、数据库和 HTTP 响应走真实路径。
	info, err := os.Stat(media)
	check(t, err)
	dev := uint64(info.Sys().(*syscall.Stat_t).Dev)
	current := dev
	var lookupErr error
	s.volume.linuxDevice = func(id string) (uint64, error) {
		if id != uuid {
			t.Fatal("wrong lookup")
		}
		return current, lookupErr
	}
	id := folders(t, s, "")[0].ID
	request(t, s, "PUT", "/progress/"+id, `{"position_ms":100,"duration_ms":500,"expected_revision":0}`, 200)
	offline := func() {
		if !strings.Contains(request(t, s, "GET", "/health", "", 200).Body.String(), `"media_available":false`) {
			t.Fatal("wrong health")
		}
		for _, path := range []string{"/folders", "/stream/" + id, "/play/" + id, "/hls/" + id + "/0/index.m3u8"} {
			request(t, s, "GET", path, "", 503)
		}
		if get[progress](t, s, "/progress/"+id).Position != 100 {
			t.Fatal("lost progress")
		}
	}
	current = dev + 1
	offline()
	current, lookupErr = dev, os.ErrNotExist
	offline()
	lookupErr = nil
	if folders(t, s, "")[0].ID != id || request(t, s, "GET", "/stream/"+id, "", 200).Body.String() != sample {
		t.Fatal("reconnect failed")
	}
}

func TestDriveFailureStatus(t *testing.T) {
	for reason, want := range map[error]int{syscall.EIO: 503, syscall.ENODEV: 503, syscall.ENXIO: 503, os.ErrNotExist: 404} {
		w := httptest.NewRecorder()
		mediaError(w, &os.PathError{Op: "open", Path: "private", Err: reason})
		if w.Code != want || strings.Contains(w.Body.String(), "private") {
			t.Fatal("wrong storage error response")
		}
	}
}
