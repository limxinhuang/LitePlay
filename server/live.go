package main

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"
)

type trafficSlot struct {
	second int64
	bytes  int64
}
type playMeter struct {
	mu       sync.Mutex
	activity map[int64]time.Time
	buckets  [30]trafficSlot
}

func (m *playMeter) record(id int64, now time.Time, n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.activity == nil {
		m.activity = make(map[int64]time.Time)
	}
	m.activity[id] = now
	if n == 0 {
		return
	}
	second := now.Unix()
	b := &m.buckets[second%30]
	if b.second != second {
		*b = trafficSlot{second: second}
	}
	b.bytes += int64(n)
}

func (m *playMeter) forget(id int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.activity, id)
}

type liveStats struct {
	Active  []int64   `json:"active"`
	Rate    float64   `json:"bytes_per_second"`
	History [30]int64 `json:"history"`
}

func (m *playMeter) snapshot(now time.Time) liveStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := liveStats{Active: []int64{}}
	for id, last := range m.activity {
		if now.Sub(last) >= 15*time.Second {
			delete(m.activity, id)
			continue
		}
		out.Active = append(out.Active, id)
	}
	for _, b := range m.buckets {
		age := now.Unix() - b.second
		if age < 0 || age >= 30 {
			continue
		}
		out.History[29-age] = b.bytes
		if age < 5 {
			out.Rate += float64(b.bytes) / 5
		}
	}
	return out
}

type measuredResponse struct {
	http.ResponseWriter
	meter    *playMeter
	id       int64
	now      func() time.Time
	success  bool
	progress bool
}

func (w *measuredResponse) WriteHeader(status int) {
	w.success = status == 200 || status == 206
	w.ResponseWriter.WriteHeader(status)
}
func (w *measuredResponse) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if w.success && n > 0 {
		if w.progress {
			w.meter.record(w.id, w.now(), 0)
		} else {
			w.meter.record(w.id, w.now(), n)
		}
	}
	return n, err
}

// 只记录成功响应写出的媒体字节，排除 HEAD、播放列表、字幕及错误响应。
// 定期提交进度的播放器即使已经缓冲完成，也会保持活跃。
func (a *access) servePlayback(w http.ResponseWriter, r *http.Request, id int64, stop <-chan struct{}) {
	path := r.URL.Path
	if strings.HasPrefix(path, "/trash/") && r.Method == "PUT" {
		a.trashVideo(w, r, id)
		return
	}
	if path == "/folders" && a.s.vault != nil && r.Header.Get("Authorization") != "" && a.s.canTrash(id) {
		w.Header().Set("X-LitePlay-Trash", "7")
	}
	media := r.Method == "GET" && (strings.HasPrefix(path, "/stream/") || (strings.HasPrefix(path, "/hls/") && strings.HasSuffix(path, ".m4s")))
	progress := r.Method == "PUT" && strings.HasPrefix(path, "/progress/")
	if media || progress {
		w = &measuredResponse{ResponseWriter: w, meter: &a.traffic, id: id, now: a.now, success: true, progress: progress}
	}
	if stop != nil {
		w = guardedWriter{w, stop}
	}
	a.s.ServeHTTP(w, r)
}

type hostStats struct {
	CPU         *float64 `json:"cpu"`
	Temperature *float64 `json:"temperature"`
	Load        *float64 `json:"load"`
	Memory      uint64   `json:"memory"`
	Available   uint64   `json:"available"`
	Throttled   *uint32  `json:"throttled"`
}
type hostMonitor struct {
	mu          sync.Mutex
	last        time.Time
	total, idle uint64
	cached      hostStats
}

func (m *hostMonitor) usage(total, idle uint64) *float64 {
	previous, rest := m.total, m.idle
	m.total, m.idle = total, idle
	if previous == 0 || total <= previous || idle < rest || idle-rest > total-previous {
		return nil
	}
	usage := 100 * (1 - float64(idle-rest)/float64(total-previous))
	return &usage
}

func (m *hostMonitor) sample(ctx context.Context) hostStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	if time.Since(m.last) >= 2*time.Second {
		m.cached = m.read(ctx)
		m.last = time.Now()
	}
	return m.cached
}

func (a *access) live(w http.ResponseWriter, r *http.Request) {
	stats := a.monitor.sample(r.Context())
	var remote *remoteWindow
	if info := a.route.Load(); info != nil {
		remote = info.meter.window(time.Now())
	}
	reply(w, 200, map[string]any{"system": stats, "playback": a.traffic.snapshot(a.now()), "remote": remote})
}

// Keep only aggregate counters for the last 30 seconds, without file or device IDs.
type remoteRequests struct {
	second             int64
	requests, replaced int
}
type remoteWindow struct {
	Requests int     `json:"requests"`
	Replaced int     `json:"replaced"`
	Mbps     float64 `json:"mbps"`
	Active   bool    `json:"active"`
}

// Called while holding the stream lock.
func (m *remoteMeter) recordRequest(second int64, replaced bool) {
	b := &m.requests[second%30]
	if b.second != second {
		*b = remoteRequests{second: second}
	}
	b.requests++
	if replaced {
		b.replaced++
	}
}

func (m *remoteMeter) window(now time.Time) *remoteWindow {
	result := &remoteWindow{Mbps: m.traffic.snapshot(now).Rate * 8 / 1e6}
	m.Lock()
	defer m.Unlock()
	result.Active = m.stream != nil
	for _, b := range m.requests {
		if age := now.Unix() - b.second; age >= 0 && age < 30 {
			result.Requests += b.requests
			result.Replaced += b.replaced
		}
	}
	return result
}

type smartReport struct {
	Status      string `json:"status"`
	Temperature *int   `json:"temperature,omitempty"`
	Hours       *int64 `json:"hours,omitempty"`
	Reallocated *int64 `json:"reallocated,omitempty"`
	Pending     *int64 `json:"pending,omitempty"`
	Snapshot    int64  `json:"snapshot,omitempty"`
}

func (a *access) smart(w http.ResponseWriter, r *http.Request) {
	if !a.smartBusy.TryLock() {
		fail(w, 409)
		return
	}
	defer a.smartBusy.Unlock()
	root, err := a.s.root()
	if err != nil {
		reply(w, 200, smartReport{Status: "offline"})
		return
	}
	defer root.Close()
	reply(w, 200, readSmart(r.Context(), root, a.s.volume.expected))
}
