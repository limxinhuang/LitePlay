package main

import (
	"context"
	"fmt"
	"io"
	"liteplay/server/internal/movesource"
	"liteplay/server/internal/movetest"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 只影响测试请求。用 TLS 回环模拟每次请求的往返延迟、抖动、上传耗时和一次已落盘但回执丢失。
type moveWire struct {
	base    http.RoundTripper
	rate    int
	rtt     time.Duration
	calls   int
	sent    int64
	lost    time.Time
	resumed time.Duration
}

func (w *moveWire) RoundTrip(r *http.Request) (*http.Response, error) {
	w.calls++
	delay := w.rtt + time.Duration(w.calls%3-1)*w.rtt/10
	chunk := r.Method == "PUT"
	if chunk {
		delay += time.Duration(r.ContentLength*8) * time.Second / time.Duration(w.rate*1000000)
	}
	select {
	case <-time.After(delay):
	case <-r.Context().Done():
		r.Body.Close()
		return nil, r.Context().Err()
	}
	resp, err := w.base.RoundTrip(r)
	if err != nil || !chunk || resp.StatusCode != 200 {
		return resp, err
	}
	w.sent += r.ContentLength
	if w.lost.IsZero() {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		w.lost = time.Now()
		return nil, io.ErrUnexpectedEOF
	}
	if w.resumed == 0 {
		w.resumed = time.Since(w.lost)
	}
	return resp, nil
}

func TestMoveLinkMatrix(t *testing.T) {
	if os.Getenv("LITEPLAY_MOVE_MATRIX") != "1" {
		t.Skip("仅显式运行网络矩阵")
	}
	for _, rate := range []int{2, 5, 10, 20} {
		for _, ms := range []int{50, 150, 500} {
			t.Run(fmt.Sprintf("%dMbps-%dms", rate, ms), func(t *testing.T) {
				e, m, ts, _, tree, _, _ := transferFixture(t)
				m.sink.SetPolicy(0, rate, nil)
				caps, err := e.Capabilities()
				check(t, err)
				const n = 1 << 20
				src := filepath.Join(tree.SourceA, "sample.mkv")
				movetest.WriteFile(t, src, 72, n)
				task, err := e.Prepare([]string{src}, caps.RootDirID)
				check(t, err)
				check(t, e.Submit(task))
				wire := &moveWire{base: ts.Client().Transport, rate: rate, rtt: time.Duration(ms) * time.Millisecond}
				e.Client = &http.Client{Transport: wire, Timeout: 15 * time.Second}
				start := time.Now()
				ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
				defer cancel()
				_, err = e.Run(ctx, task, movesource.RunOptions{MaxMbps: 100, ChunkBytes: 256 << 10, BackoffBase: 100 * time.Millisecond, PollEvery: 50 * time.Millisecond})
				check(t, err)
				speed := 8 * n / time.Since(start).Seconds() / 1e6
				_, used, reserved, _ := m.sink.QuotaOverview()
				t.Logf("Mbps=%.3f retransmit=%.3f recovery_ms=%d charged=%d", speed, float64(wire.sent-n)/n, wire.resumed.Milliseconds(), used)
				if speed > float64(rate)*1.01 || wire.resumed <= 0 || wire.sent != n || used != n || reserved != 0 {
					t.Fatal("速率、续传或额度异常")
				}
				if movetest.MustHash(t, src) != movetest.MustHash(t, filepath.Join(tree.Target, "sample.mkv")) {
					t.Fatal("内容不符")
				}
			})
		}
	}
}
