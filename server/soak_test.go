package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

// 默认做短回归。指定 LITEPLAY_SOAK=8h 可在独立临时库中持续运行。
func TestReconnectSoak(t *testing.T) {
	var duration time.Duration
	if raw := os.Getenv("LITEPLAY_SOAK"); raw != "" {
		var err error
		duration, err = time.ParseDuration(raw)
		if err != nil || duration <= 0 {
			t.Fatal("invalid LITEPLAY_SOAK")
		}
	}
	base := t.TempDir()
	media := filepath.Join(base, "drive")
	parked := filepath.Join(base, "disconnected")
	data := filepath.Join(base, "sqlite")
	s := startTest(t, media, data)
	a := newAccess(s)
	device := pairDevice(t, a)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	check(t, err)
	a.host = listener.Addr().String()
	url := "http://" + a.host
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, endpoint{listener, a}) }()
	shutdown := sync.OnceValue(func() error {
		stop()
		return <-done
	})
	// 即使断言提前失败，也等并发取流和 HTTP 处理器退出后再关库、清理临时目录。
	defer shutdown()
	client := &http.Client{Timeout: 8 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 6}}
	defer client.CloseIdleConnections()
	var wg sync.WaitGroup
	defer wg.Wait()
	var longest time.Duration
	call := func(method, path, body string, status int, output any) {
		t.Helper()
		r, err := http.NewRequest(method, url+path, bytes.NewBufferString(body))
		check(t, err)
		r.Header.Set("Authorization", "Bearer "+device.Token)
		start := time.Now()
		res, err := client.Do(r)
		longest = max(longest, time.Since(start))
		if err != nil {
			t.Fatalf("%s failed after %s (%T)", method, time.Since(start), err)
		}
		defer res.Body.Close()
		if res.StatusCode != status {
			t.Fatalf("HTTP %d, want %d", res.StatusCode, status)
		}
		if output != nil {
			check(t, json.NewDecoder(res.Body).Decode(output))
		}
		_, err = io.Copy(io.Discard, res.Body)
		check(t, err)
	}
	online := func(want bool) {
		t.Helper()
		var health struct {
			Available *bool `json:"media_available"`
		}
		call("GET", "/health", "", 200, &health)
		if health.Available == nil || *health.Available != want {
			t.Fatal("wrong volume state")
		}
	}
	online(false)
	call("GET", "/folders", "", 503, nil)
	check(t, os.Mkdir(media, 0700))
	source := filepath.Join(media, "sample.mkv")
	pattern := make([]byte, 1<<20)
	for i := range pattern {
		pattern[i] = byte((i*31 + i/1021) % 251)
	}
	check(t, os.WriteFile(source, pattern, 0600))
	index := func() string {
		t.Helper()
		var dir struct{ Items []item }
		call("GET", "/folders", "", 200, &dir)
		if len(dir.Items) != 1 || dir.Items[0].Size != int64(len(pattern)) {
			t.Fatal("bad directory")
		}
		return dir.Items[0].ID
	}
	id := index()
	stream := "/stream/" + id
	endpoint := "/progress/" + id
	read := func(offset int) error {
		const block = 64 << 10
		r, err := http.NewRequest("GET", url+stream, nil)
		if err != nil {
			return err
		}
		r.Header.Set("Authorization", "Bearer "+device.Token)
		r.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, offset+block-1))
		res, err := client.Do(r)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		b, err := io.ReadAll(io.LimitReader(res.Body, block+1))
		if err != nil || res.StatusCode != 206 || !bytes.Equal(b, pattern[offset:offset+block]) {
			return fmt.Errorf("bad range HTTP %d", res.StatusCode)
		}
		return nil
	}
	var saved progress
	started := time.Now()
	next := started
	rounds, reconnects := 0, 0
	var baseline uint64
	var stats runtime.MemStats
	for {
		rounds++
		if rounds == 1 || rounds%10 == 0 {
			check(t, os.Rename(media, parked))
			online(false)
			call("GET", "/folders", "", 503, nil)
			call("GET", stream, "", 503, nil)
			var current progress
			call("GET", endpoint, "", 200, &current)
			if current.Revision != saved.Revision || current.Position != saved.Position {
				t.Fatal("offline progress lost")
			}
			check(t, os.Rename(parked, media))
			online(true)
			if index() != id {
				t.Fatal("media ID changed")
			}
			reconnects++
		}
		errors := make(chan error, 4)
		for i := range 4 {
			offset := (rounds*4099 + i*7919) % (len(pattern) - (64 << 10))
			wg.Go(func() { errors <- read(offset) })
		}
		body := fmt.Sprintf(`{"position_ms":%d,"duration_ms":3150000,"expected_revision":%d}`, (rounds*5000)%2900000+1000, saved.Revision)
		call("PUT", endpoint, body, 200, &saved)
		wg.Wait()
		close(errors)
		for err := range errors {
			check(t, err)
		}
		if saved.Revision != int64(rounds) {
			t.Fatal("unexpected revision")
		}
		if rounds%10 == 0 {
			call("PUT", endpoint, body, 409, nil)
		}
		if rounds == 1 || rounds%60 == 0 {
			runtime.GC()
			runtime.ReadMemStats(&stats)
			if rounds == 1 {
				baseline = stats.HeapAlloc
			}
			if duration > 0 {
				t.Logf("rounds=%d heap=%d goroutines=%d", rounds, stats.HeapAlloc, runtime.NumGoroutine())
			}
		}
		if rounds >= 10 && time.Since(started) >= duration {
			break
		}
		if duration > 0 {
			next = next.Add(time.Second)
			time.Sleep(time.Until(next))
		}
	}
	check(t, shutdown())
	t.Logf("longest non-stream response headers: %s", longest.Round(time.Millisecond))
	check(t, s.db.Close())
	restarted := startTest(t, media, data)
	p, err := restarted.playback(id, nil)
	check(t, err)
	if p != saved {
		t.Fatal("restart progress mismatch")
	}
	after, err := os.ReadFile(source)
	check(t, err)
	if sha256.Sum256(pattern) != sha256.Sum256(after) {
		t.Fatal("source changed")
	}
	runtime.GC()
	runtime.ReadMemStats(&stats)
	t.Logf("elapsed=%s ranges=%d writes=%d reconnects=%d heap=%d->%d", time.Since(started).Round(time.Millisecond), 4*rounds, rounds, reconnects, baseline, stats.HeapAlloc)
}
