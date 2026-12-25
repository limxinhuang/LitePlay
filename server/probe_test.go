package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func requireTools(t *testing.T) {
	t.Helper()
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip(name + " unavailable")
		}
	}
}
func testVideo(t *testing.T, media, name string, extra ...string) {
	t.Helper()
	requireTools(t)
	args := []string{"-v", "error", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=24"}
	args = append(args, extra...)
	args = append(args, "-t", "24", "-c:v", "libx264", "-threads", "2", "-pix_fmt", "yuv420p", "-g", "48", "-sc_threshold", "0", filepath.Join(media, name))
	if b, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("sample failed %v %s", err, b)
	}
}
func TestDirectPlan(t *testing.T) {
	media := t.TempDir()
	testVideo(t, media, "第 1 集.mp4", "-an")
	s := startTest(t, media, t.TempDir())
	id := folders(t, s, "")[0].ID
	p := get[playbackPlan](t, s, "/play/"+id)
	if p.Mode != "direct" || p.Duration != 24000 || p.Video.Codec != "h264" || p.Message != "" {
		t.Fatalf("%+v", p)
	}
	check(t, os.WriteFile(filepath.Join(media, "第 1 集.mp4"), []byte("changed"), 0600))
	request(t, s, "GET", "/play/"+id, "", 404)
}
