package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"liteplay/server/internal/movesource"
	"liteplay/server/internal/movetest"
)

// 在同一引擎和账本上连续执行。每 5 秒最多一个 64 KiB 合成样本，8 小时约 1.1 GiB 三份数据。
func TestMoveCopySoak(t *testing.T) {
	raw := os.Getenv("LITEPLAY_MOVE_SOAK")
	if raw == "" {
		t.Skip("仅显式运行搬移稳定性测试")
	}
	dur, err := time.ParseDuration(raw)
	if err != nil || dur <= 0 || dur > 8*time.Hour {
		t.Fatal("限定 0 到 8 小时")
	}
	e, m, _, meter, tree, _, _ := transferFixture(t)
	start := time.Now()
	count := 0
	var high uint64
	for time.Since(start) < dur {
		round := time.Now()
		caps, err := e.Capabilities()
		check(t, err)
		if caps.FreeBytes < 3<<30 {
			t.Fatal("剩余空间低于 3 GiB，停止测试")
		}
		name := fmt.Sprintf("loop-%06d.mp4", count)
		path := filepath.Join(tree.SourceA, name)
		movetest.WriteFile(t, path, int64(100+count), 65536)
		task, err := e.Prepare([]string{path}, caps.RootDirID)
		check(t, err)
		check(t, e.Submit(task))
		ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
		_, err = e.Run(ctx, task, movesource.RunOptions{PollEvery: 50 * time.Millisecond})
		cancel()
		check(t, err)
		if movetest.MustHash(t, path) != movetest.MustHash(t, filepath.Join(tree.Target, name)) {
			t.Fatal("内容不一致")
		}
		if stats := meter.window(time.Now()); stats.Requests != 0 {
			t.Fatal("影响播放计数")
		}
		count++
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		high = max(high, mem.HeapAlloc)
		if count%60 == 0 {
			t.Logf("rounds=%d heap=%d goroutines=%d", count, mem.HeapAlloc, runtime.NumGoroutine())
		}
		time.Sleep(min(5*time.Second-time.Since(round), dur-time.Since(start)))
	}
	_, used, reserved, _ := m.sink.QuotaOverview()
	if reserved != 0 {
		t.Fatal("残留预留额度")
	}
	tree.VerifyOutside(t)
	t.Logf("rounds=%d heap_sample_max=%d goroutines=%d month_bytes=%d", count, high, runtime.NumGoroutine(), used)
}
