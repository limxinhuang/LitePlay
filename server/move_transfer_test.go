package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"liteplay/server/internal/moveproto"
	"liteplay/server/internal/movesource"
	"liteplay/server/internal/movetest"
)

// transferFixture 起真实 TLS 服务与已完成兑换的引擎。
func transferFixture(t *testing.T) (*movesource.Engine, *moveService, *httptest.Server, *remoteMeter, movetest.Tree, *access, tls.Certificate) {
	return transferFixtureWithFilter(t, nil)
}

func transferFixtureWithFilter(t *testing.T, filter func(http.Handler) http.Handler) (*movesource.Engine, *moveService, *httptest.Server, *remoteMeter, movetest.Tree, *access, tls.Certificate) {
	t.Helper()
	a, m, tree := moveFixture(t)
	meter := &remoteMeter{dir: t.TempDir(), limit: 10 << 30}
	var ts *httptest.Server
	var handler http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.playbackOnly(ts.Listener.Addr().String(), meter).ServeHTTP(w, r)
	})
	if filter != nil {
		handler = filter(handler)
	}
	ts = httptest.NewUnstartedServer(handler)
	leaf, der := engineLeafCert(t)
	ts.TLS = &tls.Config{Certificates: []tls.Certificate{leaf}}
	ts.StartTLS()
	t.Cleanup(ts.Close)
	e, secret, err := m.sink.CreateEnrollment("公司电脑", "", 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	b := moveproto.Binding{
		Protocol: moveproto.Version, Instance: m.sink.Instance(),
		RelayHost: "127.0.0.1", RelayPort: 7099,
		Certificate: base64.StdEncoding.EncodeToString(der),
		Enrollment:  e.ID,
		Secret:      base64.StdEncoding.EncodeToString(secret),
		Expires:     time.Now().Add(10 * time.Minute).UnixMilli(),
		Alias:       "公司电脑",
		Fingerprint: moveproto.Fingerprint(der),
	}
	raw, _ := json.Marshal(b)
	eng, err := movesource.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	eng.Base = ts.URL
	if _, err := eng.ImportBinding(raw); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Enroll("公司电脑"); err != nil {
		t.Fatal(err)
	}
	return eng, m, ts, meter, tree, a, leaf
}

func TestMoveInterruptedChunk(t *testing.T) {
	for _, fault := range []string{"short-body", "legacy-400", "permanent-400", "missing-404"} {
		t.Run(fault, func(t *testing.T) {
			const chunk = 512 << 10
			var puts, first, checks atomic.Int32
			e, m, _, _, tree, _, _ := transferFixtureWithFilter(t, func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == moveproto.Root+"/status" && puts.Load() == 2 {
						if checks.Add(1) == 1 && fault == "legacy-400" {
							// 上传中断后，第一次读取断点信息也可能失败。
							moveFail(w, "", 503, moveproto.Retryable, 0)
							return
						}
					}
					if r.Method == "PUT" {
						n := puts.Add(1)
						if r.Header.Get(moveproto.HeaderOffset) == "0" {
							first.Add(1)
						}
						if n == 2 && fault == "short-body" {
							r.Body = io.NopCloser(io.LimitReader(r.Body, chunk/2))
						} else if n == 2 && fault == "missing-404" {
							moveFail(w, "", 404, moveproto.Invalid, 0)
							return
						} else if (n == 2 && fault == "legacy-400") || (n >= 2 && fault == "permanent-400") {
							moveFail(w, "", 400, moveproto.Invalid, 0)
							return
						}
					}
					next.ServeHTTP(w, r)
				})
			})
			m.sink.SetPolicy(0, 100, nil)
			src := filepath.Join(tree.SourceA, "sample.mkv")
			movetest.WriteFile(t, src, 47, chunk*2)
			caps, err := e.Capabilities()
			check(t, err)
			task, err := e.Prepare([]string{src}, caps.RootDirID)
			check(t, err)
			check(t, e.Submit(task))
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			_, err = e.Run(ctx, task, movesource.RunOptions{ChunkBytes: chunk, BackoffBase: time.Millisecond, PollEvery: 10 * time.Millisecond})
			if first.Load() != 1 {
				t.Fatal("重复上传已确认的第一块")
			}
			if fault == "permanent-400" || fault == "missing-404" {
				var pe *movesource.Error
				want := int32(5)
				if fault == "missing-404" {
					want = 2
				}
				if !errors.As(err, &pe) || pe.Code != moveproto.Invalid || puts.Load() != want {
					t.Fatalf("未按上限停止: puts=%d err=%v", puts.Load(), err)
				}
				return
			}
			check(t, err)
			if checks.Load() == 0 || puts.Load() != 3 || movetest.MustHash(t, src) != movetest.MustHash(t, filepath.Join(tree.Target, "sample.mkv")) {
				t.Fatal("未从服务端确认的断点恢复或最终文件不一致")
			}
			_, used, reserved, _ := m.sink.QuotaOverview()
			want := int64(2 * chunk)
			if fault == "short-body" {
				want += chunk / 2
			}
			if used != want || reserved != 0 {
				t.Fatalf("流量结算不符: used=%d reserved=%d", used, reserved)
			}
		})
	}
}

// C01/C03/C08 端到端：多来源目录选文件 → 冻结清单 → 分块 → 回读 →
// 无覆盖发布 → 新鲜回执逐项核对。源文件全部保留，播放额度零消费。
func TestMoveCopyEndToEnd(t *testing.T) {
	eng, m, _, meter, tree, _, _ := transferFixture(t)
	p1 := filepath.Join(tree.SourceA, "影片一.mkv")
	movetest.WriteFile(t, p1, 101, 600000)
	p2 := filepath.Join(tree.SourceB, "影片二.mp4")
	movetest.WriteFile(t, p2, 102, 1300000)
	caps, err := eng.Capabilities()
	if err != nil {
		t.Fatal(err)
	}
	task, err := eng.Prepare([]string{p1, p2}, caps.RootDirID)
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.SaveTask(task); err != nil {
		t.Fatal(err)
	}
	if err := eng.Submit(task); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	rec, err := eng.Run(ctx, task, movesource.RunOptions{MaxMbps: 100, PollEvery: 50 * time.Millisecond})
	if err != nil {
		t.Fatalf("复制失败: %v", err)
	}
	if len(rec.Files) != 2 || rec.Challenge == "" {
		t.Fatalf("回执 %+v", rec)
	}
	// 目标哈希与源一致；源保留。
	for i, p := range []string{p1, p2} {
		name := filepath.Base(p)
		if movetest.MustHash(t, filepath.Join(tree.Target, name)) != task.Files[i].SHA256 {
			t.Fatalf("目标哈希不符 %s", name)
		}
		if movetest.MustHash(t, p) != task.Files[i].SHA256 {
			t.Fatalf("源被改动 %s", name)
		}
	}
	// 保护副本存在。
	for _, f := range task.Files {
		pp := filepath.Join(tree.Target, ".lpmove-keep", "p", task.BatchID, f.FileID)
		if movetest.MustHash(t, pp) != f.SHA256 {
			t.Fatal("保护副本不符")
		}
	}
	// 播放计量零污染。
	if stats := meter.window(time.Now()); stats.Requests != 0 {
		t.Fatalf("播放计数 %+v", stats)
	}
	meter.Lock()
	used := meter.state.Used
	meter.Unlock()
	if used != 0 {
		t.Fatalf("播放额度 %d", used)
	}
	devices, _ := m.sink.Devices()
	if len(devices) != 1 {
		t.Fatalf("设备数 %d", len(devices))
	}
	tree.VerifyOutside(t)
}

// C06：短断网后先查状态再续传，不从零重传。
func TestMoveCopyResumeAfterDisconnect(t *testing.T) {
	eng, _, ts, meter, tree, a, leaf := transferFixture(t)
	p1 := filepath.Join(tree.SourceA, "断网.mkv")
	movetest.WriteFile(t, p1, 103, 900000)
	caps, err := eng.Capabilities()
	if err != nil {
		t.Fatal(err)
	}
	task, err := eng.Prepare([]string{p1}, caps.RootDirID)
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Submit(task); err != nil {
		t.Fatal(err)
	}
	// 先传一部分（两个块）。
	f := task.Files[0]
	data, err := os.ReadFile(p1)
	if err != nil {
		t.Fatal(err)
	}
	part := data[:600000]
	sum := sha256.Sum256(part)
	if _, err := eng.PutChunk(task.BatchID, f.FileID, caps.MountEpoch, 0, part, hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	// 断网：关闭服务端。
	ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = eng.Run(ctx, task, movesource.RunOptions{BackoffBase: 50 * time.Millisecond, PollEvery: 50 * time.Millisecond, MaxMbps: 100})
	if err == nil {
		t.Fatal("断网应失败")
	}
	// 恢复：同一助手新端点，代次未变。
	var ts2 *httptest.Server
	ts2 = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.playbackOnly(ts2.Listener.Addr().String(), meter).ServeHTTP(w, r)
	}))
	ts2.TLS = &tls.Config{Certificates: []tls.Certificate{leaf}}
	ts2.StartTLS()
	defer ts2.Close()
	eng.Base = ts2.URL
	ctx2, cancel2 := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel2()
	rec, err := eng.Run(ctx2, task, movesource.RunOptions{MaxMbps: 100, PollEvery: 50 * time.Millisecond})
	if err != nil {
		t.Fatalf("续传失败: %v", err)
	}
	if len(rec.Files) != 1 {
		t.Fatal("回执文件数")
	}
	if movetest.MustHash(t, filepath.Join(tree.Target, "断网.mkv")) != f.SHA256 {
		t.Fatal("续传后哈希不符")
	}
	tree.VerifyOutside(t)
}

// C12：上传期间取消，受控停止；源保留。
func TestMoveCopyCancel(t *testing.T) {
	eng, _, _, _, tree, _, _ := transferFixture(t)
	p1 := filepath.Join(tree.SourceA, "取消.mkv")
	movetest.WriteFile(t, p1, 104, 4000000)
	caps, err := eng.Capabilities()
	if err != nil {
		t.Fatal(err)
	}
	task, err := eng.Prepare([]string{p1}, caps.RootDirID)
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Submit(task); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := eng.Run(ctx, task, movesource.RunOptions{MaxMbps: 2, PollEvery: 50 * time.Millisecond})
		done <- err
	}()
	time.Sleep(300 * time.Millisecond)
	st, err := eng.BatchStatus(task.BatchID)
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Cancel(task.BatchID, st.Revision); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("取消后未停止")
	}
	st, _ = eng.BatchStatus(task.BatchID)
	if st.State != moveproto.StateCancelled {
		t.Fatalf("状态 %s", st.State)
	}
	if _, err := os.Lstat(filepath.Join(tree.Target, "取消.mkv")); !os.IsNotExist(err) {
		t.Fatal("取消后仍发布")
	}
	if movetest.MustHash(t, p1) != task.Files[0].SHA256 {
		t.Fatal("源被改动")
	}
	tree.VerifyOutside(t)
}

// 播放优先端到端：活跃流期间上传等待，恢复后完成。
func TestMoveCopyPlaybackPriority(t *testing.T) {
	eng, m, _, _, tree, _, _ := transferFixture(t)
	var busy atomic.Bool
	busy.Store(true)
	m.SetBusyProbe(func() bool { return busy.Load() })
	p1 := filepath.Join(tree.SourceA, "优先.mkv")
	movetest.WriteFile(t, p1, 105, 300000)
	caps, err := eng.Capabilities()
	if err != nil {
		t.Fatal(err)
	}
	task, err := eng.Prepare([]string{p1}, caps.RootDirID)
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Submit(task); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(400 * time.Millisecond)
		busy.Store(false)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := eng.Run(ctx, task, movesource.RunOptions{MaxMbps: 100, BackoffBase: 100 * time.Millisecond, PollEvery: 50 * time.Millisecond}); err != nil {
		t.Fatalf("播放优先后应完成: %v", err)
	}
	if movetest.MustHash(t, filepath.Join(tree.Target, "优先.mkv")) != task.Files[0].SHA256 {
		t.Fatal("哈希不符")
	}
	tree.VerifyOutside(t)
}

// C02（部分）：危险样本在冻结前拒绝。
func TestMovePrepareGuards(t *testing.T) {
	eng, _, _, _, tree, _, _ := transferFixture(t)
	caps, err := eng.Capabilities()
	if err != nil {
		t.Fatal(err)
	}
	zero := filepath.Join(tree.SourceA, "零.mkv")
	if err := os.WriteFile(zero, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Prepare([]string{zero}, caps.RootDirID); err == nil {
		t.Fatal("零字节未拒绝")
	}
	txt := filepath.Join(tree.SourceA, " note.txt")
	if err := os.WriteFile(txt, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Prepare([]string{txt}, caps.RootDirID); err == nil {
		t.Fatal("非视频未拒绝")
	}
	if _, err := eng.Prepare([]string{tree.SourceA}, caps.RootDirID); err == nil {
		t.Fatal("目录未拒绝")
	}
	missing := filepath.Join(tree.SourceA, "不存在.mkv")
	if _, err := eng.Prepare([]string{missing}, caps.RootDirID); err == nil {
		t.Fatal("缺失未拒绝")
	}
	good := filepath.Join(tree.SourceA, "好.mkv")
	movetest.WriteFile(t, good, 106, 1000)
	dup := filepath.Join(tree.SourceB, "好.MKV")
	movetest.WriteFile(t, dup, 107, 1000)
	if _, err := eng.Prepare([]string{good, dup}, caps.RootDirID); err == nil {
		t.Fatal("批内重名未拒绝")
	}
	tree.VerifyOutside(t)
}

// C03（>4 GiB）：稀疏大文件在头部、跨 2^32 边界与尾部写确定性字节，
// 分块上传、权威偏移与独立哈希必须全部正确，无 32 位溢出。
// 由 LITEPLAY_MOVE_LARGE=1 显式启用；需要临时目录所在盘约 10 GiB 空闲。
func TestMoveCopyLargeFile(t *testing.T) {
	if os.Getenv("LITEPLAY_MOVE_LARGE") != "1" {
		t.Skip("设置 LITEPLAY_MOVE_LARGE=1 启用 >4 GiB 大文件测试（需约 10 GiB 空闲磁盘）")
	}
	eng, m, _, meter, tree, _, _ := transferFixture(t)
	// 仅这个本机回环夹具不设带宽上限，否则 5 Mbps 传 4 GiB 必然超过测试超时。
	m.sink.SetPolicy(0, 0, nil)
	const size = int64(4<<30) + 1234567
	p1 := filepath.Join(tree.SourceA, "大文件.mkv")
	f, err := os.Create(p1)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	head := movetest.Bytes(201, 1<<20)
	mid := movetest.Bytes(202, 8192)
	tail := movetest.Bytes(203, 1<<20)
	regions := []struct {
		at   int64
		data []byte
	}{{0, head}, {(1 << 32) - 4096, mid}, {size - 1<<20, tail}}
	for _, w := range regions {
		if _, err := f.WriteAt(w.data, w.at); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	caps, err := eng.Capabilities()
	if err != nil {
		t.Fatal(err)
	}
	task, err := eng.Prepare([]string{p1}, caps.RootDirID)
	if err != nil {
		t.Fatal(err)
	}
	if task.Files[0].Size != size {
		t.Fatalf("清单长度 %d", task.Files[0].Size)
	}
	if err := eng.Submit(task); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	start := time.Now()
	// 显式协商到块上限 4 MiB：每块同步+检查点为固定开销，大块摊薄持久化成本。
	rec, err := eng.Run(ctx, task, movesource.RunOptions{ChunkBytes: 4 << 20, MaxMbps: 100000, PollEvery: 200 * time.Millisecond})
	if err != nil {
		t.Fatalf("大文件复制失败: %v", err)
	}
	t.Logf("大文件复制完成：%d 字节，耗时 %v", size, time.Since(start).Round(time.Millisecond))
	if len(rec.Files) != 1 || rec.Files[0].Size != size {
		t.Fatalf("回执 %+v", rec.Files)
	}
	st, err := eng.BatchStatus(task.BatchID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Files[0].DurableOffset != size {
		t.Fatalf("权威偏移 %d", st.Files[0].DurableOffset)
	}
	// 独立哈希：目标、源、保护副本。
	target := filepath.Join(tree.Target, "大文件.mkv")
	if movetest.MustHash(t, target) != task.Files[0].SHA256 {
		t.Fatal("目标哈希不符")
	}
	if movetest.MustHash(t, p1) != task.Files[0].SHA256 {
		t.Fatal("源被改动")
	}
	pp := filepath.Join(tree.Target, ".lpmove-keep", "p", task.BatchID, task.Files[0].FileID)
	if movetest.MustHash(t, pp) != task.Files[0].SHA256 {
		t.Fatal("保护副本不符")
	}
	// 边界字节：从目标回读跨 2^32 区域、头部与尾部比对；稀疏区域必须全零。
	tf, err := os.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	defer tf.Close()
	for _, c := range regions {
		got := make([]byte, len(c.data))
		if _, err := tf.ReadAt(got, c.at); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, c.data) {
			t.Fatalf("偏移 %d 边界字节不符", c.at)
		}
	}
	zero := make([]byte, 4096)
	if _, err := tf.ReadAt(zero, 1<<30); err != nil {
		t.Fatal(err)
	}
	for _, b := range zero {
		if b != 0 {
			t.Fatal("稀疏区域非全零")
		}
	}
	// 播放计量零污染。
	if stats := meter.window(time.Now()); stats.Requests != 0 {
		t.Fatalf("播放计数 %+v", stats)
	}
	meter.Lock()
	used := meter.state.Used
	meter.Unlock()
	if used != 0 {
		t.Fatalf("播放额度 %d", used)
	}
	tree.VerifyOutside(t)
}
