package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type encodeInfo struct {
	Seconds       float64
	Height, Width int
	Codec         string
	Audio, HDR    bool
}

// Restrict input to the seekable descriptor inherited from the media guard.
// In particular, never allow playlists or external URLs in a source file.
var encodeInput = []string{"-v", "error", "-protocol_whitelist", "fd", "-format_whitelist", "mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,avi,mpegts,mpeg,asf,flv", "-fd", "0", "-i", "fd:"}

func inspectEncode(ctx context.Context, f *os.File) (encodeInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	args := []string{"-show_entries", "format=duration:stream=codec_type,codec_name,width,height,color_transfer:stream_disposition=attached_pic", "-of", "json"}
	raw, err := runTool(ctx, f, "ffprobe", 512<<10, append(args, encodeInput...)...)
	var probe struct {
		Format  struct{ Duration string }
		Streams []struct {
			Type          string `json:"codec_type"`
			Codec         string `json:"codec_name"`
			Transfer      string `json:"color_transfer"`
			Height, Width int
			Disposition   struct {
				Cover int `json:"attached_pic"`
			}
		}
	}
	var m encodeInfo
	if err != nil || json.Unmarshal(raw, &probe) != nil {
		return m, os.ErrInvalid
	}
	m.Seconds, err = strconv.ParseFloat(probe.Format.Duration, 64)
	for _, t := range probe.Streams {
		if t.Type == "audio" {
			m.Audio = true
		}
		if t.Type == "video" && t.Disposition.Cover == 0 && m.Height == 0 {
			m.Height = t.Height
			m.Width = t.Width
			m.Codec = t.Codec
			m.HDR = t.Transfer == "smpte2084" || t.Transfer == "arib-std-b67"
		}
	}
	if err != nil || math.IsNaN(m.Seconds) || m.Seconds <= 0 || m.Seconds > 7*86400 || m.Width < 2 || m.Height < 2 {
		return m, os.ErrInvalid
	}
	return m, nil
}

func encodeArgs(c encodeConfig, codec string, seconds float64) []string {
	rate := c.Kbps - 160
	kb := func(n int) string { return strconv.Itoa(n) + "k" }
	filter := fmt.Sprintf("scale=w='min(iw,%d)':h='min(ih,%d)':force_original_aspect_ratio=decrease:force_divisible_by=2:flags=fast_bilinear,setsar=1,format=yuv420p", c.Height*16/9, c.Height)
	args := []string{"-nostdin", "-n", "-hide_banner", "-threads", "2", "-filter_threads", "1", "-progress", "pipe:2", "-nostats"}
	args = append(args, encodeInput...)
	args = append(args, "-map", "0:V:0", "-map", "0:a:0?", "-sn", "-dn", "-map_metadata", "-1", "-map_chapters", "-1",
		"-vf", filter, "-fpsmax", "30", "-c:v", codec, "-b:v", kb(rate), "-maxrate", kb(rate*11/10), "-bufsize", kb(rate*2), "-g", "60")
	if codec == "libx264" {
		args = append(args, "-preset", "veryfast", "-threads", "2")
	}
	return append(args, "-c:a", "aac", "-b:a", "128k", "-ac", "2", "-moov_size", strconv.Itoa(65536+int(seconds*1600)), "-f", "mp4", "-fd", "1", "fd:")
}
func (q *renditions) convert(ctx context.Context, j *encodeJob, f *os.File, meta encodeInfo, c encodeConfig, out *os.File, limit int64) (string, string) {
	codecs := []string{"libx264"}
	if hardwareEncoder() {
		codecs = []string{"h264_v4l2m2m", "libx264"}
	}
	for _, codec := range codecs {
		if ctx.Err() != nil {
			return "stopped", ""
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			break
		}
		q.mu.Lock()
		j.State = "encoding"
		j.Encoder = codec
		q.pct = 0
		q.eta = 0
		q.mu.Unlock()
		cmd := exec.CommandContext(ctx, "ffmpeg", encodeArgs(c, codec, meta.Seconds)...)
		cmd.Stdin = f
		if out.Truncate(0) != nil {
			break
		}
		if _, err := out.Seek(0, 0); err != nil {
			break
		}
		cmd.Stdout = out
		setupWorker(cmd)
		output, e := cmd.StderrPipe()
		if e != nil {
			break
		}
		if e = cmd.Start(); e != nil {
			output.Close()
			break
		}
		lowerPriority(cmd.Process)
		done := make(chan error, 1)
		go func() {
			scanner := bufio.NewScanner(output)
			for scanner.Scan() {
				if value, ok := strings.CutPrefix(scanner.Text(), "out_time_us="); ok {
					n, e := strconv.ParseInt(value, 10, 64)
					if e == nil {
						q.mu.Lock()
						q.pct = min(99, max(0, int(float64(n)/10000/meta.Seconds)))
						q.mu.Unlock()
					}
				}
			}
			done <- cmd.Wait()
		}()
		reason := q.monitor(ctx, cmd.Process, done, out, limit, c)
		if reason != "encoder" {
			return reason, codec
		}

	}
	return "编码失败，请检查 FFmpeg、片源或存储空间", ""
}
func (q *renditions) monitor(ctx context.Context, p *os.Process, done <-chan error, out *os.File, limit int64, c encodeConfig) string {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	paused := false
	running := 0
	stalled := 0
	var written int64
	stop := func(why string) string { _ = p.Kill(); <-done; return why }
	for {
		select {
		case err := <-done:
			if ctx.Err() != nil {
				return "stopped"
			}
			if err != nil {
				return "encoder"
			}
			return ""
		case <-ctx.Done():
			return stop("stopped")
		case <-ticker.C:
			q.mu.Lock()
			conf := q.Config
			if !paused {
				running++
			}
			if q.pct > 0 {
				q.eta = running * (100 - q.pct) / q.pct
			}
			q.mu.Unlock()
			if !conf.Enabled {
				return stop("stopped")
			}
			hold := q.busy() || conf.Paused
			if hold != paused {
				if !suspendWorker(p, hold) {
					return stop("stopped")
				}
				paused = hold
			}
			var st os.FileInfo
			var e error = os.ErrInvalid
			if out != nil {
				st, e = out.Stat()
			}
			if e == nil && (st.Size() >= limit || q.outputFree(out) <= int64(c.Reserve)*gigabyte) {
				return stop("space")
			}
			if !paused {
				stalled++
				if e == nil && st.Size() != written {
					written = st.Size()
					stalled = 0
				}
				// A stalled hardware encoder must not hold the queue indefinitely.
				if stalled >= 300 {
					return stop("encoder")
				}
			}
		}
	}
}
