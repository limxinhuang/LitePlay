package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// FFmpeg 只能读取已校验的文件句柄。fd: 支持随机定位，禁止联网、播放列表和外部文件引用。
var inputArgs = []string{"-v", "error", "-protocol_whitelist", "fd", "-format_whitelist", "mov,mp4,m4a,3gp,3g2,mj2,matroska,webm", "-fd", "0", "-i", "fd:"}
var toolSlots = make(chan struct{}, 2)

type boundedOutput struct {
	bytes.Buffer
	limit int
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		return 0, errors.New("output too large")
	}
	return b.Buffer.Write(p)
}

// 避免嵌入的 bytes.Buffer.ReadFrom 绕过 Write 限制。
func (b *boundedOutput) ReadFrom(r io.Reader) (int64, error) {
	return io.Copy(struct{ io.Writer }{b}, r)
}
func runTool(ctx context.Context, f *os.File, name string, limit int, args ...string) ([]byte, error) {
	select {
	case toolSlots <- struct{}{}:
		defer func() { <-toolSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, name, args...)
	out := boundedOutput{limit: limit}
	cmd.Stdin = f
	cmd.Stdout = &out
	err := cmd.Run()
	return out.Bytes(), err
}

type track struct {
	BFrames int    `json:"has_b_frames,omitempty"`
	Rate    string `json:"avg_frame_rate,omitempty"`
	Index   int    `json:"index"`
	Codec   string `json:"codec_name"`
	Type    string `json:"codec_type"`
	Pixel   string `json:"pix_fmt,omitempty"`
	Tags    struct {
		Language string `json:"language"`
		Title    string `json:"title"`
	} `json:"tags"`
	Disposition struct {
		Cover int `json:"attached_pic"`
	} `json:"disposition"`
}
type playbackPlan struct {
	FolderID  string `json:"folder_id,omitempty"`
	start     float64
	Mode      string  `json:"mode"`
	Duration  int64   `json:"duration_ms"`
	Video     track   `json:"video"`
	Audio     []track `json:"audio"`
	Subtitles []track `json:"subtitles"`
	Message   string  `json:"message,omitempty"`
}

func (t track) text() bool {
	switch t.Codec {
	case "subrip", "ass", "ssa", "webvtt", "mov_text", "text":
		return true
	}
	return false
}
func probe(ctx context.Context, f *os.File, v item) playbackPlan {
	p := playbackPlan{Mode: "unsupported", Audio: []track{}, Subtitles: []track{}}
	mp4 := mediaType(v.Name) == "video/mp4" || mediaType(v.Name) == "video/quicktime"
	args := []string{"-of", "json", "-show_entries", "stream=index,codec_type,codec_name,pix_fmt,has_b_frames,avg_frame_rate:stream_tags=language,title:stream_disposition=attached_pic:format=duration,start_time"}
	b, err := runTool(ctx, f, "ffprobe", 512<<10, append(args, inputArgs...)...)
	var data struct {
		Streams []track
		Format  struct {
			Duration string
			Start    string `json:"start_time"`
		}
	}
	if err != nil || json.Unmarshal(b, &data) != nil {
		p.Message = "无法探测媒体，请检查文件及服务端 ffprobe 的 fd 协议支持。"
		if mp4 {
			p.Mode = "direct"
			p.Message += " 已尝试直接播放。"
		}
		return p
	}
	p.start, _ = strconv.ParseFloat(data.Format.Start, 64)
	duration, _ := strconv.ParseFloat(data.Format.Duration, 64)
	p.Duration = int64(duration*1000 + 0.5)
	for _, t := range data.Streams {
		switch t.Type {
		case "video":
			if p.Video.Codec == "" && t.Disposition.Cover == 0 {
				p.Video = t
			}
		case "audio":
			p.Audio = append(p.Audio, t)
		case "subtitle":
			p.Subtitles = append(p.Subtitles, t)
		}
	}
	video := p.Video
	if video.Codec == "" {
		p.Message = "未找到视频轨道。"
		return p
	}
	if video.Codec != "h264" && video.Codec != "hevc" {
		p.Message = "Safari 暂不支持此视频编码（" + strings.ToUpper(video.Codec) + "），请使用原生客户端。"
		return p
	}
	if video.Pixel != "yuv420p" && video.Pixel != "yuvj420p" && !(video.Codec == "hevc" && video.Pixel == "yuv420p10le") {
		p.Message = "此视频的像素格式 " + video.Pixel + " 可能无法硬解，请使用原生客户端。"
		return p
	}
	if mp4 && (len(p.Audio) == 0 || p.Audio[0].Codec == "aac" || p.Audio[0].Codec == "mp3") {
		p.Mode = "direct"
	} else if p.Duration <= 0 {
		p.Message = "无法确定原片时长，请使用原生客户端。"
	} else if _, err := exec.LookPath("ffmpeg"); err != nil {
		p.Message = "兼容播放需要在服务端安装 FFmpeg。"
	} else {
		p.Mode = "hls"
	}
	return p
}

func (s *server) plan(w http.ResponseWriter, r *http.Request, id string) {
	f, v := s.openVideo(w, id)
	if f == nil {
		return
	}
	defer f.Close()
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	p := probe(ctx, f, v)
	if dir := filepath.Dir(v.path); s.selected.Load().allows(dir, true) {
		_ = s.db.QueryRowContext(ctx, "SELECT id FROM media WHERE library=? AND path=? AND kind='folder'", s.library, dir).Scan(&p.FolderID)
	}
	reply(w, 200, p)
}
