package main

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRenditionLinuxPause(t *testing.T) {
	s, q, _ := encodeFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, "sleep", "19")
	setupWorker(child)
	check(t, child.Start())
	done := make(chan error, 1)
	go func() { done <- child.Wait() }()
	q.Config.Enabled = true
	s.streams.Store(1)
	end := make(chan string, 1)
	cfg := q.Config
	go func() { end <- q.monitor(ctx, child.Process, done, nil, 1000, cfg) }()
	waitState := func(paused bool) {
		until := time.Now().Add(4 * time.Second)
		for time.Now().Before(until) {
			raw, e := os.ReadFile("/proc/" + strconv.Itoa(child.Process.Pid) + "/status")
			if e == nil && strings.Contains(string(raw), "State:\tT") == paused {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("expected paused", paused)
	}
	waitState(true)
	s.streams.Store(0)
	waitState(false)
	q.transfer.Store(1)
	waitState(true)
	q.transfer.Store(0)
	q.mu.Lock()
	q.Config.Paused = true
	q.mu.Unlock()
	time.Sleep(1200 * time.Millisecond)
	waitState(true)
	q.mu.Lock()
	q.Config.Paused = false
	q.mu.Unlock()
	waitState(false)
	cancel()
	if reason := <-end; reason != "stopped" {
		t.Fatalf("shutdown: %s", reason)
	}
}
