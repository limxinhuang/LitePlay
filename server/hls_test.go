package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func frameHashes(t *testing.T, name string) []string {
	t.Helper()
	data, err := exec.Command("ffmpeg", "-v", "error", "-threads", "2", "-i", name, "-map", "0:v:0", "-fps_mode", "passthrough", "-f", "framehash", "-").Output()
	check(t, err)
	var frames []string
	for line := range strings.Lines(string(data)) {
		if strings.HasPrefix(line, "#") {
			continue
		}
		frames = append(frames, strings.TrimSpace(line[strings.LastIndex(line, ",")+1:]))
	}
	return frames
}
func TestHLSPlayback(t *testing.T) {
	media := t.TempDir()
	sub := filepath.Join(t.TempDir(), "字幕.srt")
	check(t, os.WriteFile(sub, []byte("1\n00:00:13,500 --> 00:00:16,000\n字幕验证\n"), 0600))
	// 只使用数字静音验证音频格式转换。
	testVideo(t, media, episode, "-f", "lavfi", "-i", "anullsrc=r=48000", "-i", sub, "-c:a", "ac3", "-c:s", "srt")
	src := filepath.Join(media, episode)
	hash := func() [32]byte { b, err := os.ReadFile(src); check(t, err); return sha256.Sum256(b) }
	before := hash()
	s := startTest(t, media, t.TempDir())
	id := folders(t, s, "")[0].ID
	plan := get[playbackPlan](t, s, "/play/"+id)
	if plan.Mode != "hls" || len(plan.Audio) != 1 || plan.Audio[0].Codec != "ac3" || len(plan.Subtitles) != 1 {
		t.Fatalf("%+v", plan)
	}
	root := "/hls/" + id + "/0/"
	vtt := request(t, s, "GET", "/sub/"+id+"/0.vtt", "", 200)
	if !strings.Contains(vtt.Body.String(), "WEBVTT") || !strings.Contains(vtt.Body.String(), "字幕验证") {
		t.Fatal("VTT")
	}
	request(t, s, "GET", "/sub/"+id+"/1.vtt", "", 422)
	list := request(t, s, "GET", root+"index.m3u8", "", 200).Body.String()
	var stored []byte
	check(t, s.db.QueryRow("SELECT cuts FROM hls_index WHERE media_id=?", id).Scan(&stored))
	if string(stored) != "[0,10000,20000,24000]" {
		t.Fatal("unexpected stored cuts")
	}
	t.Log(list)
	if !strings.Contains(list, "#EXT-X-ENDLIST") || !strings.Contains(list, "1.m4s") {
		t.Fatal("playlist")
	}
	request(t, s, "GET", root+"../foo", "", 404)
	request(t, s, "GET", root+"-1.mp4", "", 404)
	request(t, s, "GET", root+"999.m4s", "", 404)
	gate := newAccess(s)
	for _, path := range []string{root + "index.m3u8", root + "1.mp4", root + "1.m4s", "/sub/" + id + "/0.vtt", "/play/" + id} {
		if accessRequest(gate, "GET", path, "", "").Code != 401 {
			t.Fatal("missing authentication")
		}
	}
	original := frameHashes(t, src)
	var all []string
	for i := 0; i < strings.Count(list, "#EXTINF:"); i++ {
		base := fmt.Sprintf("%s%d", root, i)
		init := request(t, s, "GET", base+".mp4", "", 200).Body.Bytes()
		data := request(t, s, "GET", base+".m4s", "", 200).Body.Bytes()
		tmp := filepath.Join(t.TempDir(), "check.mp4")
		check(t, os.WriteFile(tmp, append(init, data...), 0600))
		streams, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name,duration", "-of", "compact", tmp).Output()
		check(t, err)
		if !bytes.Contains(streams, []byte("aac")) || !bytes.Contains(streams, []byte("h264")) {
			t.Fatal("codecs")
		}
		frames := frameHashes(t, tmp)
		t.Logf("segment %d: %d frames %s", i, len(frames), streams)
		all = append(all, frames...)
	}
	if len(original) != len(all) {
		t.Errorf("frames %d / %d", len(all), len(original))
	}
	for i := range min(len(original), len(all)) {
		if all[i] != original[i] {
			t.Fatalf("frame %d differs", i)
		}
	}
	if hash() != before {
		t.Fatal("source changed")
	}
}
func TestMediaLimits(t *testing.T) {
	out := boundedOutput{limit: 20}
	if _, err := out.ReadFrom(strings.NewReader(strings.Repeat("x", 30))); err == nil || out.Len() > 20 {
		t.Fatal("output limit")
	}
	for _, b := range [][]byte{nil, []byte("0000moof"), {0, 0, 0, 8, 'm', 'd', 'a', 't'}} {
		if _, _, err := fragment(b); err == nil {
			t.Fatal("incomplete mp4")
		}
	}
}

func TestSegmentIndex(t *testing.T) {
	s, media, data := fixture(t)
	id := folders(t, s, "")[0].ID
	p := playbackPlan{Duration: 24000, Video: track{Index: 1}}
	_, err := s.db.Exec("INSERT INTO hls_index VALUES(?,1,0,24000,?)", id, []byte("[0,10000,20000,24000]"))
	check(t, err)
	check(t, s.db.Close())
	s = startTest(t, media, data)
	f, err := os.Open(filepath.Join(media, episode))
	check(t, err)
	defer f.Close()
	// 模拟字节不能被 ffprobe 解析，必须命中重启后的索引才能取到边界。
	cuts, err := s.segmentCuts(t.Context(), id, f, p)
	check(t, err)
	if !slices.Equal(cuts, []int64{0, 10000, 20000, 24000}) {
		t.Fatal("bad segment bounds")
	}
	for _, invalid := range [][]int64{nil, {0}, {1, 24000}, {0, 5000, 4000, 24000}, {0, 23000}} {
		if validCuts(invalid, p.Duration) {
			t.Fatal("invalid cuts accepted")
		}
	}
	check(t, f.Close())
	check(t, os.WriteFile(filepath.Join(media, episode), []byte("replacement"), 0600))
	if folders(t, s, "")[0].ID == id {
		t.Fatal("old id reused")
	}
	var count int
	check(t, s.db.QueryRow("SELECT count(*) FROM hls_index").Scan(&count))
	if count != 0 {
		t.Fatal("stale index")
	}
}

func TestHEVCAACSegments(t *testing.T) {
	requireTools(t)
	media := t.TempDir()
	src := filepath.Join(media, episode)
	args := []string{"-v", "error", "-f", "lavfi", "-i", "testsrc2=size=256x144:rate=24000/1001",
		"-f", "lavfi", "-i", "anullsrc=r=48000", "-t", "26", "-c:a", "aac", "-c:v", "libx265", "-preset", "ultrafast",
		"-x265-params", "log-level=error:pools=2:frame-threads=1:keyint=73:scenecut=0:open-gop=0", src}
	if _, err := exec.Command("ffmpeg", args...).Output(); err != nil {
		t.Fatal(err)
	}
	s := startTest(t, media, t.TempDir())
	id := folders(t, s, "")[0].ID
	root := "/hls/" + id + "/0/"
	list := request(t, s, "GET", root+"index.m3u8", "", 200).Body.String()
	t.Log(list)
	original := frameHashes(t, src)
	var all []string
	for i := 0; i < strings.Count(list, "#EXTINF:"); i++ {
		base := fmt.Sprintf("%s%d", root, i)
		init := request(t, s, "GET", base+".mp4", "", 200).Body.Bytes()
		if !bytes.Contains(init, []byte("hvc1")) || !bytes.Contains(init, []byte("mp4a")) {
			t.Fatal("HEVC/AAC tags")
		}
		data := request(t, s, "GET", base+".m4s", "", 200).Body.Bytes()
		tmp := filepath.Join(t.TempDir(), "check.mp4")
		check(t, os.WriteFile(tmp, append(init, data...), 0600))
		frames := frameHashes(t, tmp)
		t.Logf("segment %d starts at frame %d, length %d", i, slices.Index(original, frames[0]), len(frames))
		all = append(all, frames...)
	}
	if !slices.Equal(all, original) {
		t.Fatalf("HEVC mismatch %d / %d frames", len(all), len(original))
	}
}
