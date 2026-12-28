package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// 兼容输出只驻留内存。一次运行一个分片任务，限制老款 Intel 机器的峰值负载。
const maxSegment = 96 << 20
const idleExpiry = 90 * time.Second

var remuxSlot = make(chan struct{}, 1)

type compatibility struct {
	id          string
	plan        playbackPlan
	cuts        []int64
	key         string
	init, media []byte
	expiry      *time.Timer
}

func (c *compatibility) resetTimer() {
	if c.expiry != nil {
		c.expiry.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(idleExpiry, func() {
		remuxSlot <- struct{}{}
		defer func() { <-remuxSlot }()
		if c.expiry == timer {
			*c = compatibility{}
		}
	})
	c.expiry = timer
}

var errFormat = errors.New("unsupported media timeline")

// 按时间跳读索引，找出各区间实际能独立起播的视频包。用原片毫秒划分整个点播时间线。
func keyframes(ctx context.Context, f *os.File, p playbackPlan) ([]int64, error) {
	if p.Duration <= 0 || p.Duration > 24*60*60*1000 {
		return nil, errFormat
	}
	cuts := []int64{0}
	for base := int64(0); base < p.Duration; base += 8000000 {
		var intervals []string
		for ms := base; ms < base+8000000 && ms < p.Duration; ms += 10000 {
			intervals = append(intervals, fmt.Sprintf("%.3f%%+#1", float64(ms)/1000+p.start))
		}
		args := []string{"-select_streams", strconv.Itoa(p.Video.Index), "-read_intervals", strings.Join(intervals, ","), "-show_packets", "-show_entries", "packet=pts_time,flags", "-of", "csv=p=0"}
		b, err := runTool(ctx, f, "ffprobe", 512<<10, append(args, inputArgs...)...)
		if err != nil {
			return nil, err
		}
		for line := range strings.Lines(string(b)) {
			fields := strings.Split(line, ",")
			if len(fields) < 2 || !strings.Contains(fields[1], "K") {
				continue
			}
			pts, err := strconv.ParseFloat(fields[0], 64)
			if err != nil {
				continue
			}
			ms := int64(math.Round((pts - p.start) * 1000))
			if ms-cuts[len(cuts)-1] >= 2000 && ms <= p.Duration-1000 {
				cuts = append(cuts, ms)
			}
		}
	}
	cuts = append(cuts, p.Duration)
	if !validCuts(cuts, p.Duration) {
		return nil, errFormat
	}
	return cuts, nil
}

func validCuts(cuts []int64, duration int64) bool {
	if duration <= 0 || duration > 24*60*60*1000 || len(cuts) < 2 || cuts[0] != 0 || cuts[len(cuts)-1] != duration {
		return false
	}
	for i := 1; i < len(cuts); i++ {
		if cuts[i] <= cuts[i-1] || cuts[i]-cuts[i-1] > 30000 {
			return false
		}
	}
	return true
}

// 只持久化已验证的毫秒边界。缓存不可用时照常生成，不影响原片直传。
func (s *server) segmentCuts(ctx context.Context, id string, f *os.File, p playbackPlan) ([]int64, error) {
	var raw []byte
	var cuts []int64
	err := s.db.QueryRowContext(ctx, `SELECT cuts FROM hls_index
		WHERE media_id=? AND video_track=? AND start_sec=? AND duration_ms=? AND length(cuts)<=131072`,
		id, p.Video.Index, p.start, p.Duration).Scan(&raw)
	if err == nil && json.Unmarshal(raw, &cuts) == nil && validCuts(cuts, p.Duration) {
		return cuts, nil
	}
	cuts, err = keyframes(ctx, f, p)
	if err != nil {
		return nil, err
	}
	raw, err = json.Marshal(cuts)
	if err == nil {
		_, _ = s.db.ExecContext(ctx, `INSERT OR REPLACE INTO hls_index(media_id,video_track,start_sec,duration_ms,cuts)
			VALUES(?,?,?,?,?)`, id, p.Video.Index, p.start, p.Duration, raw)
	}
	return cuts, nil
}

func playlist(cuts []int64) []byte {
	var longest int64
	for i := 1; i < len(cuts); i++ {
		longest = max(longest, cuts[i]-cuts[i-1])
	}
	var out strings.Builder
	fmt.Fprintf(&out, "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXT-X-INDEPENDENT-SEGMENTS\n#EXT-X-TARGETDURATION:%d\n#EXT-X-MEDIA-SEQUENCE:0\n", (longest+999)/1000)
	for i, start := range cuts[:len(cuts)-1] {
		// 每个任务独立从零生成解码时间戳，不能沿用上一段的初始化信息。
		if i != 0 {
			out.WriteString("#EXT-X-DISCONTINUITY\n")
		}
		fmt.Fprintf(&out, "#EXT-X-MAP:URI=\"%d.mp4\"\n#EXTINF:%.3f,\n%d.m4s\n", i, float64(cuts[i+1]-start)/1000, i)
	}
	out.WriteString("#EXT-X-ENDLIST\n")
	return []byte(out.String())
}

// 仅保留第一个完整的 moof + mdat。为了让复用器在下一个关键帧切开，输入会略微越过片段末尾。
func fragment(data []byte) ([]byte, []byte, error) {
	start := -1
	for i := 0; i+8 <= len(data); {
		size := int(binary.BigEndian.Uint32(data[i:]))
		if size < 8 || size > len(data)-i {
			break
		}
		switch string(data[i+4 : i+8]) {
		case "moof":
			start = i
		case "mdat":
			if start > 0 {
				return data[:start], data[start : i+size], nil
			}
		}
		i += size
	}
	return nil, nil, errFormat
}
func remux(ctx context.Context, f *os.File, p playbackPlan, audio int, start, end int64) ([]byte, []byte, error) {
	// 向关键帧之后偏移少量时间，避免输入 seek 的 B 帧预滚落到前一个 GOP。
	at := start
	if at > 0 {
		at += 250
	}
	args := []string{"-nostdin", "-ss", fmt.Sprintf("%.3f", float64(at)/1000), "-noaccurate_seek"}
	args = append(args, inputArgs...)
	args = append(args, "-map", "0:"+strconv.Itoa(p.Video.Index), "-c:v", "copy")
	if p.Video.Codec == "hevc" {
		args = append(args, "-tag:v", "hvc1")
	}
	if audio >= 0 {
		t := p.Audio[audio]
		// 复用器按首个视频包的 DTS 切分。补偿 B 帧重排和 seek 预滚，
		// 否则首段音频会在画面之前结束，浏览器在边界停顿。
		delay := float64(at-start) / 1000
		num, den, _ := strings.Cut(p.Video.Rate, "/")
		n, _ := strconv.ParseFloat(num, 64)
		d, _ := strconv.ParseFloat(den, 64)
		if d > 0 && n/d >= 10 && n/d <= 240 && p.Video.BFrames > 0 {
			delay += float64(p.Video.BFrames) * d / n
		}
		filter := fmt.Sprintf("setts=pts=PTS-STARTPTS-%.6f/TB:dts=DTS-STARTDTS-%.6f/TB", delay, delay)
		args = append(args, "-bsf:a", filter)
		args = append(args, "-map", "0:"+strconv.Itoa(t.Index))
		if t.Codec == "aac" {
			args = append(args, "-c:a", "copy")
		} else {
			args = append(args, "-c:a", "aac", "-ac", "2", "-b:a", "160k", "-threads:a", "1")
		}
	}
	args = append(args, "-map_metadata", "-1", "-map_chapters", "-1", "-t", fmt.Sprintf("%.3f", float64(end-at+600)/1000),
		"-movflags", "+frag_keyframe+empty_moov+default_base_moof+skip_trailer+negative_cts_offsets",
		"-min_frag_duration", strconv.FormatInt(max(1, end-start-100)*1000, 10), "-f", "mp4", "pipe:1")
	b, err := runTool(ctx, f, "ffmpeg", maxSegment, args...)
	if err != nil {
		return nil, nil, err
	}
	return fragment(b)
}
func (s *server) loadCompatible(ctx context.Context, f *os.File, v item, parts []string) ([]byte, string, int) {
	c := &s.compat
	if c.id != v.ID {
		p := probe(ctx, f, v)
		if p.Mode == "unsupported" || p.Video.Codec == "" {
			return nil, "", 422
		}
		c.id, c.plan, c.cuts, c.key, c.init, c.media = v.ID, p, nil, "", nil, nil
	}
	p := c.plan
	if parts[0] == "sub" {
		n, err := strconv.Atoi(strings.TrimSuffix(parts[2], ".vtt"))
		if err != nil || n < 0 || n >= len(p.Subtitles) || !p.Subtitles[n].text() {
			return nil, "", 422
		}
		args := append([]string{"-nostdin"}, inputArgs...)
		args = append(args, "-map", "0:"+strconv.Itoa(p.Subtitles[n].Index), "-c:s", "webvtt", "-f", "webvtt", "pipe:1")
		b, err := runTool(ctx, f, "ffmpeg", 4<<20, args...)
		if err != nil {
			return nil, "", 422
		}
		return b, "text/vtt; charset=utf-8", 200
	}
	audio, err := strconv.Atoi(parts[2])
	if err != nil || audio < -1 || audio >= len(p.Audio) {
		return nil, "", 400
	}
	if len(c.cuts) == 0 {
		cuts, err := s.segmentCuts(ctx, v.ID, f, p)
		if err != nil {
			return nil, "", 422
		}
		c.cuts = cuts
	}
	if parts[3] == "index.m3u8" {
		return playlist(c.cuts), "application/vnd.apple.mpegurl", 200
	}
	num, ext, _ := strings.Cut(parts[3], ".")
	n, err := strconv.Atoi(num)
	if err != nil || n < 0 || n >= len(c.cuts)-1 || (ext != "m4s" && ext != "mp4") {
		return nil, "", 404
	}
	key := fmt.Sprintf("%d/%d", audio, n)
	if c.key != key {
		init, media, err := remux(ctx, f, p, audio, c.cuts[n], c.cuts[n+1])
		if err != nil {
			return nil, "", 422
		}
		c.init, c.media, c.key = init, media, key
	}
	if ext == "mp4" {
		return c.init, "video/mp4", 200
	}
	return c.media, "video/iso.segment", 200
}

func (s *server) compatible(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if (parts[0] == "hls" && len(parts) != 4) || (parts[0] == "sub" && (len(parts) != 3 || !strings.HasSuffix(parts[2], ".vtt"))) {
		fail(w, 404)
		return
	}
	f, v := s.openVideo(w, parts[1])
	if f == nil {
		return
	}
	defer f.Close()
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	if g, ok := w.(guardedWriter); ok {
		go func() {
			select {
			case <-g.stop:
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	select {
	case remuxSlot <- struct{}{}:
	case <-ctx.Done():
		fail(w, 504)
		return
	}
	data, mime, status := func() ([]byte, string, int) {
		defer func() { <-remuxSlot }()
		defer s.compat.resetTimer()
		return s.loadCompatible(ctx, f, v, parts)
	}()
	if ctx.Err() != nil {
		fail(w, 504)
		return
	}
	if status != 200 {
		fail(w, status)
		return
	}
	w.Header().Set("Content-Type", mime)
	http.ServeContent(&streamWriter{ResponseWriter: w}, r, "", time.Time{}, bytes.NewReader(data))
}
