package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"liteplay/server/internal/movesink"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const gigabyte = 1000000000

type encodeConfig struct {
	Enabled bool `json:"enabled"`
	Paused  bool `json:"paused"`
	Height  int  `json:"height"`
	Kbps    int  `json:"kbps"`
	Reserve int  `json:"reserve"`
	Limit   int  `json:"limit"`
}
type encodeJob struct {
	Disk    bool   `json:"disk,omitempty"`
	Key     string `json:"key"`
	Name    string `json:"name"`
	State   string `json:"state"`
	Reason  string `json:"reason,omitempty"`
	Size    int64  `json:"size"`
	Token   string `json:"token,omitempty"`
	Height  int    `json:"height,omitempty"`
	Kbps    int    `json:"kbps,omitempty"`
	Encoder string `json:"encoder,omitempty"`
	path    string
}
type encodeManifest struct {
	Pending string                `json:"pending,omitempty"`
	Config  encodeConfig          `json:"config"`
	Jobs    map[string]*encodeJob `json:"jobs"`
}
type renditions struct {
	mu sync.Mutex
	encodeManifest
	s                      *server
	dir                    string
	wake                   chan struct{}
	rescan                 bool
	active, note           string
	pct, eta               int
	transfer, lastTransfer atomic.Int64
}

var variantID = regexp.MustCompile("^[0-9a-f]{32}$")

func variantKey(v item) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d:%d", v.path, v.key, v.Size, v.mtime))))
}
func (q *renditions) save() error {
	return putPrivate(filepath.Join(q.dir, "queue.json"), q.encodeManifest)
}
func newRenditions(s *server, data string) (*renditions, error) {
	dir := filepath.Join(data, "renditions", s.library+"-"+strings.ToLower(s.volume.expected))
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	q := &renditions{s: s, dir: dir, wake: make(chan struct{}, 1), rescan: true}
	q.Config = encodeConfig{Height: 1080, Kbps: 4000, Reserve: 12, Limit: 48}
	q.Jobs = make(map[string]*encodeJob)
	raw, e := os.ReadFile(filepath.Join(dir, "queue.json"))
	if e == nil {
		if json.Unmarshal(raw, &q.encodeManifest) != nil || q.Jobs == nil || !q.Config.valid() {
			return nil, os.ErrInvalid
		}
	} else if !os.IsNotExist(e) {
		return nil, e
	}
	// Only files in this private, volume-specific application cache are managed.
	known := map[string]bool{}
	for key, j := range q.Jobs {
		if j == nil || key != j.Key {
			return nil, os.ErrInvalid
		}
		if j.State == "ready" {
			if !variantID.MatchString(j.Token) {
				return nil, os.ErrInvalid
			}
			if j.Disk {
				continue
			}
			info, err := os.Lstat(filepath.Join(dir, j.Token+".mp4"))
			if err == nil && info.Mode().IsRegular() && info.Size() == j.Size {
				known[j.Token] = true
				continue
			}
			j.Token = ""
			j.Size = 0
			j.State = "queued"
		}
		if j.State == "encoding" || j.State == "checking" || j.State == "space" {
			j.State = "queued"
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, f := range entries {
		name := f.Name()
		id, ok := strings.CutSuffix(name, ".mp4")
		if ok && variantID.MatchString(id) && !known[id] && f.Type().IsRegular() {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
	return q, nil
}
func (c encodeConfig) valid() bool {
	return (c.Height == 1080 || c.Height == 720 || c.Height == 480) && c.Kbps >= 800 && c.Kbps <= 8000 && c.Reserve >= 2 && c.Reserve <= 10000 && c.Limit >= 1 && c.Limit <= 10000
}
func (q *renditions) notify() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}
func (q *renditions) busy() bool {
	return q.s.playing() || time.Now().Unix()-q.s.lastPlay.Load() < 20 || q.transfer.Load() > 0 || time.Now().Unix()-q.lastTransfer.Load() < 15
}
func (q *renditions) disk(op, id string) (*os.File, int64, error) {
	if q.s.vault == nil {
		return nil, 0, os.ErrPermission
	}
	return q.s.vault(movesink.VaultRequest{Op: op, Token: id})
}
func (q *renditions) free() int64 {
	_, free, err := q.disk("space", "")
	if err != nil {
		return -1
	}
	return free
}
func (q *renditions) openCopy(j *encodeJob) (*os.File, error) {
	if !j.Disk {
		return os.Open(filepath.Join(q.dir, j.Token+".mp4"))
	}
	f, _, err := q.disk("open", j.Token)
	return f, err
}
func (q *renditions) allocate(token string) (*os.File, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.Pending != "" {
		return nil, os.ErrExist
	}
	q.Pending = token
	if err := q.save(); err != nil {
		q.Pending = ""
		return nil, err
	}
	f, _, err := q.disk("create", token)
	if err != nil {
		q.Pending = ""
	}
	return f, err
}

// Called under q.mu. A crash before publication leaves only this one
// recorded private file, never an untracked partially written movie.
func (q *renditions) discard() bool {
	if q.Pending == "" {
		return true
	}
	_, _, err := q.disk("remove", q.Pending)
	if err != nil && !os.IsNotExist(err) {
		return false
	}
	q.Pending = ""
	return true
}
func (q *renditions) used() int64 {
	var n int64
	for _, j := range q.Jobs {
		n += j.Size
	}
	return n
}
func (q *renditions) remove(j *encodeJob) error {
	if j.Token != "" {
		if !variantID.MatchString(j.Token) {
			return os.ErrInvalid
		}
		var err error
		if j.Disk {
			_, _, err = q.disk("remove", j.Token)
		} else {
			err = os.Remove(filepath.Join(q.dir, j.Token+".mp4"))
		}
		if err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	j.Size = 0
	j.Disk = false
	j.Token = ""
	return nil
}

// Rebuild the queue only after a complete walk. Never interpret an offline
// disk, an unreadable folder or a partial scan as deletion of a source.
func (q *renditions) scan(ctx context.Context) error {
	root, e := q.s.root()
	if e != nil {
		return e
	}
	defer root.Close()
	scope := q.s.selected.Load()
	pending := slices.Clone(scope.paths)
	found := map[string]item{}
	for len(pending) > 0 {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		path := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		entries, err := scope.readFolder(root, path)
		if err != nil {
			return err
		}
		for _, v := range entries {
			if v.Kind == "folder" {
				pending = append(pending, v.path)
				continue
			}
			if scope.allows(v.path, false) {
				found[variantKey(v)] = v
			}
		}
	}
	check, e := q.s.root()
	if e != nil {
		return e
	}
	defer check.Close()
	if scope != q.s.selected.Load() {
		return os.ErrInvalid
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for k, j := range q.Jobs {
		if _, ok := found[k]; !ok {
			if j.path != "" {
				f, _, err := inspectVideo(check, j.path)
				if err == nil {
					f.Close()
				} else if !errors.Is(err, os.ErrNotExist) {
					continue
				}
			}
			if q.remove(j) == nil {
				delete(q.Jobs, k)
			}
		}
	}
	for k, v := range found {
		j := q.Jobs[k]
		if j == nil {
			j = &encodeJob{Key: k, Name: v.Name, State: "queued"}
			q.Jobs[k] = j
		}
		j.path = v.path
		if j.State == "ready" && !j.Disk {
			j.Reason = "" // retry migration on a later scan after a disk/space error
		}
		if j.State == "space" {
			j.State = "queued"
			j.Reason = ""
		}
	}
	q.note = ""
	return q.save()
}
func toolsReady() bool {
	_, e := exec.LookPath("ffmpeg")
	_, f := exec.LookPath("ffprobe")
	return e == nil && f == nil
}
func (q *renditions) loop(ctx context.Context) {
	next := time.Time{}
	for ctx.Err() == nil {
		q.mu.Lock()
		if q.Pending != "" && q.s.vault != nil && q.discard() {
			_ = q.save()
		}
		enabled := q.Config.Enabled && q.s.vault != nil && q.Pending == ""
		scan := enabled && !q.Config.Paused && !q.busy() && (q.rescan || time.Now().After(next))
		if scan {
			q.rescan = false
		}
		q.mu.Unlock()
		if scan {
			err := q.scan(ctx)
			next = time.Now().Add(3 * time.Minute)
			if err != nil {
				q.mu.Lock()
				q.note = "无法完成扫描，请检查媒体盘和目录权限"
				q.mu.Unlock()
				next = time.Now().Add(30 * time.Second)
			}
		}
		if enabled && !q.busy() && toolsReady() && q.one(ctx) {
			continue
		}
		select {
		case <-q.wake:
		case <-ctx.Done():
			return
		case <-time.After(4 * time.Second):
		}
	}
}
func (q *renditions) one(ctx context.Context) bool {
	q.mu.Lock()
	var j *encodeJob
	c := q.Config
	if c.Enabled && !c.Paused && q.note == "" && !q.rescan && !q.busy() {
		for _, v := range q.Jobs {
			if (v.State == "queued" || (v.State == "ready" && !v.Disk && v.Reason == "")) && v.path != "" && (j == nil || natural(v.Name, j.Name) < 0) {
				j = v
			}
		}
	}
	if j == nil {
		q.mu.Unlock()
		return false
	}
	q.active = j.Key
	q.pct = 0
	q.eta = 0
	migrate := j.State == "ready"
	if !migrate {
		j.State = "checking"
	}
	j.Reason = ""
	q.mu.Unlock()
	var state, why string
	if migrate {
		state, why = "ready", q.migrate(ctx, j, c)
	} else {
		state, why = q.process(ctx, j, c)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.active = ""
	if state == "ready" && j.Disk {
		q.Pending = ""
	} else {
		q.discard()
	}
	if ctx.Err() != nil && state != "ready" {
		state, why = "queued", ""
	}
	j.State = state
	j.Reason = why
	if err := q.save(); err != nil {
		q.note = "保存队列失败，请检查应用数据盘空间"
	} else if migrate && j.Disk {
		_ = os.Remove(filepath.Join(q.dir, j.Token+".mp4"))
	}
	return true
}
func (q *renditions) source(j *encodeJob) (*os.File, item, error) {
	root, e := q.s.root()
	if e != nil {
		return nil, item{}, e
	}
	defer root.Close()
	f, v, e := inspectVideo(root, j.path)
	if e != nil {
		return nil, item{}, e
	}
	if variantKey(v) != j.Key || !q.s.selected.Load().allows(j.path, false) || !onMediaVolume(root, f) {
		f.Close()
		return nil, item{}, os.ErrInvalid
	}
	return f, v, nil
}
func (q *renditions) process(ctx context.Context, j *encodeJob, c encodeConfig) (string, string) {
	f, v, err := q.source(j)
	if err != nil {
		return "failed", "原片已变化或无法读取"
	}
	defer f.Close()
	meta, err := inspectEncode(ctx, f)
	if err != nil {
		return "failed", "无法探测视频，请检查片源和 FFmpeg 的 fd: 支持"
	}
	if meta.HDR {
		return "skipped", "HDR 片源保留原画，避免色彩失真"
	}
	estimate := int64(meta.Seconds * float64(c.Kbps) * 125)
	if v.Size <= estimate {
		return "skipped", "原片平均码率已低于目标"
	}
	q.mu.Lock()
	limit := int64(c.Limit)*gigabyte - q.used()
	q.mu.Unlock()
	if estimate <= 0 || min(limit, q.free()-int64(c.Reserve)*gigabyte) < estimate+estimate/10 {
		return "space", "等待可用空间或提高副本配额"
	}
	token := fmt.Sprintf("%x", randBytes())
	out, err := q.allocate(token)
	if err != nil {
		return "failed", "无法在移动硬盘创建副本，请检查文件共享"
	}
	defer out.Close()
	result, encoder := q.convert(ctx, j, f, meta, c, out, limit)
	if result != "" {
		if result == "stopped" {
			return "queued", ""
		}
		if result == "space" {
			return "space", "空间不足，已停止并清除临时文件"
		}
		return "failed", result
	}
	if out.Sync() != nil {
		return "failed", "副本写入硬盘失败"
	}
	info, statErr := out.Stat()
	copyMeta, probeErr := inspectEncode(ctx, out)
	if statErr != nil || probeErr != nil || copyMeta.Seconds < meta.Seconds-1 || copyMeta.Seconds > meta.Seconds+1 || copyMeta.Height > c.Height || copyMeta.Width > c.Height*16/9 || copyMeta.Codec != "h264" || (meta.Audio && !copyMeta.Audio) {
		return "failed", "副本完整性检查未通过"
	}
	if info.Size() >= v.Size {
		return "skipped", "生成的副本未节省空间"
	}
	if info.Size() > limit || q.free() < int64(c.Reserve)*gigabyte {
		return "space", "等待可用空间"
	}
	current, _, e := q.source(j)
	if e != nil {
		return "failed", "转码期间原片发生变化"
	}
	current.Close()
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.Config.Enabled || ctx.Err() != nil {
		return "queued", ""
	}
	j.Size = info.Size()
	j.Token = token
	j.Height = copyMeta.Height
	j.Encoder = encoder
	j.Kbps = c.Kbps
	j.Disk = true
	return "ready", ""
}
func randBytes() []byte { b := make([]byte, 16); rand.Read(b); return b }

// HEAD advertises an immutable variant. A stale URL must fail, never switch
// byte ranges to a different file mid-stream.
func (q *renditions) variant(v item, w http.ResponseWriter, r *http.Request) (*os.File, bool) {
	id := r.URL.Query().Get("variant")
	if q != nil {
		q.mu.Lock()
		defer q.mu.Unlock()
		j := q.Jobs[variantKey(v)]
		if j != nil && j.State == "ready" && variantID.MatchString(j.Token) {
			if (id == "" && r.Method == "HEAD") || id == j.Token {
				file, e := q.openCopy(j)
				if e == nil {
					st, err := file.Stat()
					if err == nil && st.Mode().IsRegular() && st.Size() == j.Size {
						if id != "" {
							return file, true
						}
						w.Header().Set("X-LitePlay-Variant", j.Token)
						w.Header().Set("X-LitePlay-Height", fmt.Sprint(j.Height))
					}
					file.Close()
				} else if os.IsNotExist(e) && j.Key != q.active {
					j.State, j.Reason, j.Token, j.Size, j.Disk = "queued", "", "", 0, false
					q.rescan = true
					q.notify()
				}
			}
		}
	}
	if id != "" {
		fail(w, 404)
		return nil, false
	}
	return nil, true
}

// Migrate 2011 copies only after verifying a complete read-back. Keep the old
// file available to existing readers until the new manifest is durable.
func (q *renditions) migrate(ctx context.Context, j *encodeJob, c encodeConfig) string {
	if q.free() < int64(c.Reserve)*gigabyte+j.Size {
		return "系统卡副本等待硬盘空间"
	}
	from, e := os.Open(filepath.Join(q.dir, j.Token+".mp4"))
	if e != nil {
		return "系统卡副本无法读取"
	}
	defer from.Close()
	to, e := q.allocate(j.Token)
	if e != nil {
		return "等待迁移到移动硬盘"
	}
	defer to.Close()
	a, b := sha256.New(), sha256.New()
	buf := make([]byte, 256<<10)
	for _, pair := range []struct {
		r *os.File
		w io.Writer
	}{{from, io.MultiWriter(to, a)}, {to, b}} {
		if _, e = pair.r.Seek(0, 0); e != nil {
			return "迁移读取失败"
		}
		for {
			q.mu.Lock()
			cfg := q.Config
			q.mu.Unlock()
			if ctx.Err() != nil || !cfg.Enabled {
				return ""
			}
			if cfg.Paused || q.busy() {
				time.Sleep(400 * time.Millisecond)
				continue
			}
			n, err := pair.r.Read(buf)
			if n > 0 {
				if _, e = pair.w.Write(buf[:n]); e != nil {
					return "硬盘写入失败，保留系统卡副本"
				}
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				return "迁移校验失败，保留系统卡副本"
			}
		}
		if to.Sync() != nil {
			return "迁移写入失败，保留系统卡副本"
		}
	}
	st, e := to.Stat()
	if e != nil || st.Size() != j.Size || string(a.Sum(nil)) != string(b.Sum(nil)) {
		return "迁移校验失败，保留系统卡副本"
	}
	q.mu.Lock()
	j.Disk = true
	q.mu.Unlock()
	return ""
}
