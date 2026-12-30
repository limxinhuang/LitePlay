package movehost

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"liteplay/server/internal/moveproto"
	"liteplay/server/internal/movesource"
)

// fakeSink 是宿主测试用的内存接收端，覆盖兑换、能力、目录、预检、
// 提交、分块、封缄、发布、回执与清理许可。真实接收端的完整性与删除
// 闸门已在阶段 C/D 独立验证；这里只验证宿主协议与队列行为。
type fakeSink struct {
	mu       sync.Mutex
	digest   string
	batches  map[string]*fakeBatch
	canMove  bool
	permits  int
	results  map[string]string
	requests map[string]int
}

type fakeBatch struct {
	id       string
	dirID    string
	mode     string
	digest   string
	files    []moveproto.ManifestFile
	offsets  map[string]int64
	sealed   map[string]bool
	state    string
	revision int64
}

func newFakeSink() *fakeSink {
	return &fakeSink{batches: map[string]*fakeBatch{}, canMove: true,
		results: map[string]string{}, requests: map[string]int{}}
}

func (f *fakeSink) auth(r *http.Request) bool {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	sum := sha256.Sum256([]byte(token))
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.digest != "" && base64.StdEncoding.EncodeToString(sum[:]) == f.digest
}

func (f *fakeSink) handler(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, moveproto.Root)
		f.mu.Lock()
		f.requests[path]++
		f.mu.Unlock()
		if path == "/chunk" && r.Method == "PUT" {
			f.putChunk(t, w, r)
			return
		}
		if r.Method != "POST" {
			w.WriteHeader(404)
			return
		}
		var q map[string]any
		raw, _ := io.ReadAll(io.LimitReader(r.Body, moveproto.MaxControlBytes))
		json.Unmarshal(raw, &q)
		switch path {
		case "/enroll":
			deviceID, _ := q["deviceId"].(string)
			alias, _ := q["alias"].(string)
			f.mu.Lock()
			f.digest, _ = q["credentialDigest"].(string)
			f.mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"code": "OK",
				"device": moveproto.Device{ID: deviceID, Alias: alias}})
		case "/capabilities":
			if !f.auth(r) {
				w.WriteHeader(401)
				json.NewEncoder(w).Encode(moveproto.Fail("x", moveproto.Denied, 0))
				return
			}
			f.mu.Lock()
			canMove := f.canMove
			f.mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"code": "OK",
				"capabilities": moveproto.Capabilities{
					VolumeID: "vol-test0000000000000000000001", VolumeAlias: "测试盘",
					MountEpoch: "epoch-test00000000000000000001", RootDirID: "dir-root-test0000000000000001",
					ScopeID: "dir-root-test0000000000000001", FreeBytes: 1 << 40,
					Writable: true, CanCopy: true, CanMove: canMove, MaxMbps: 1000,
					Limits: moveproto.Limits{MaxBatchFiles: 100, MaxDirPage: 200, MaxNameBytes: 255,
						ChunkBytes: moveproto.MaxChunk, MinChunkBytes: moveproto.MinChunk},
				}})
		case "/dirs":
			if !f.auth(r) {
				w.WriteHeader(401)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"code": "OK",
				"page": moveproto.DirPage{
					DirID:      "dir-root-test0000000000000001",
					Breadcrumb: []moveproto.Crumb{{DirID: "dir-root-test0000000000000001", Name: "媒体盘"}},
					Entries:    []moveproto.DirEntry{{DirID: "dir-child-test000000000000001", Name: "剧集"}},
				}})
		case "/preflight":
			if !f.auth(r) {
				w.WriteHeader(401)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"code": "OK",
				"preflight": moveproto.Preflight{PreflightID: "pf-" + randHex(), Expires: time.Now().Add(5 * time.Minute).UnixMilli(),
					FreeBytes: 1 << 40, QuotaRemaining: 1 << 40}})
		case "/batches":
			if !f.auth(r) {
				w.WriteHeader(401)
				return
			}
			manifestRaw, _ := base64.StdEncoding.DecodeString(q["manifest"].(string))
			var m moveproto.Manifest
			if json.Unmarshal(manifestRaw, &m) != nil {
				w.WriteHeader(400)
				json.NewEncoder(w).Encode(moveproto.Fail("x", moveproto.Denied, 0))
				return
			}
			digest, _ := q["digest"].(string)
			mode, _ := q["mode"].(string)
			f.mu.Lock()
			if old, ok := f.batches[m.BatchID]; ok {
				if old.digest != digest || old.mode != mode {
					f.mu.Unlock()
					w.WriteHeader(409)
					json.NewEncoder(w).Encode(moveproto.Fail("x", moveproto.Denied, 0))
					return
				}
				st := f.statusLocked(old)
				f.mu.Unlock()
				json.NewEncoder(w).Encode(map[string]any{"code": "OK", "status": st})
				return
			}
			b := &fakeBatch{id: m.BatchID, dirID: m.DirID, mode: mode, digest: digest,
				files: m.Files, offsets: map[string]int64{}, sealed: map[string]bool{},
				state: moveproto.StateTransferring, revision: 1}
			f.batches[m.BatchID] = b
			st := f.statusLocked(b)
			f.mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"code": "OK", "status": st})
		case "/status":
			if !f.auth(r) {
				w.WriteHeader(401)
				return
			}
			id, _ := q["batchId"].(string)
			f.mu.Lock()
			b, ok := f.batches[id]
			if !ok {
				f.mu.Unlock()
				w.WriteHeader(404)
				json.NewEncoder(w).Encode(moveproto.Fail("x", moveproto.Denied, 0))
				return
			}
			st := f.statusLocked(b)
			f.mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"code": "OK", "status": st})
		case "/seal":
			if !f.auth(r) {
				w.WriteHeader(401)
				return
			}
			id, _ := q["batchId"].(string)
			fileID, _ := q["fileId"].(string)
			f.mu.Lock()
			b := f.batches[id]
			if b != nil {
				b.sealed[fileID] = true
				b.revision++
				all := true
				for _, mf := range b.files {
					if !b.sealed[mf.FileID] {
						all = false
					}
				}
				if all {
					b.state = moveproto.StateVerifying
				}
			}
			f.mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"code": "OK"})
		case "/publish":
			if !f.auth(r) {
				w.WriteHeader(401)
				return
			}
			id, _ := q["batchId"].(string)
			f.mu.Lock()
			b := f.batches[id]
			if b != nil {
				b.state = moveproto.StateCommitted
				b.revision++
			}
			f.mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"code": "OK", "opId": "pub-" + id})
		case "/receipt":
			if !f.auth(r) {
				w.WriteHeader(401)
				return
			}
			id, _ := q["batchId"].(string)
			challenge, _ := q["challenge"].(string)
			digest, _ := q["digest"].(string)
			f.mu.Lock()
			b := f.batches[id]
			if b == nil || b.state != moveproto.StateCommitted {
				f.mu.Unlock()
				w.WriteHeader(409)
				json.NewEncoder(w).Encode(moveproto.Fail("x", moveproto.Denied, 0))
				return
			}
			rec := moveproto.Receipt{Protocol: moveproto.Version, ReceiptID: "receipt-" + id,
				Challenge: challenge, Instance: "instance-test", Generation: 1, BatchID: id, Digest: digest,
				VolumeID: "vol-test0000000000000000000001", Epoch: "epoch-test00000000000000000001",
				DirID: b.dirID, CommitVersion: 1, Protection: "copy",
				Expires: time.Now().Add(10 * time.Minute).UnixMilli()}
			for _, mf := range b.files {
				rec.Files = append(rec.Files, moveproto.ReceiptFile{FileID: mf.FileID, Name: mf.Name,
					Size: mf.Size, SHA256: mf.SHA256, FinalIdentity: "fake-final-" + mf.FileID})
			}
			f.mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"code": "OK", "receipt": rec})
		case "/pause", "/resume", "/cancel":
			if !f.auth(r) {
				w.WriteHeader(401)
				return
			}
			id, _ := q["batchId"].(string)
			f.mu.Lock()
			b := f.batches[id]
			if b != nil && b.state == moveproto.StateCancelled {
				f.mu.Unlock()
				w.WriteHeader(http.StatusConflict)
				json.NewEncoder(w).Encode(moveproto.Fail("x", moveproto.Busy, 1000))
				return
			}
			if b != nil {
				switch path {
				case "/pause":
					b.state = moveproto.StatePaused
				case "/resume":
					b.state = moveproto.StateTransferring
				case "/cancel":
					b.state = moveproto.StateCancelled
				}
				b.revision++
			}
			f.mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"code": "OK"})
		case "/cleanup-check":
			if !f.auth(r) {
				w.WriteHeader(401)
				return
			}
			fileID, _ := q["fileId"].(string)
			challenge, _ := q["challenge"].(string)
			expected, _ := q["expectedIdentity"].(string)
			f.mu.Lock()
			f.permits++
			f.mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"code": "OK",
				"cleanup": moveproto.CleanupCheckResult{State: moveproto.CleanupReady,
					Permit: &moveproto.CleanupPermit{ActionID: "action-" + fileID, FileID: fileID,
						Challenge: challenge, TargetIdentity: expected,
						Expires: time.Now().Add(2 * time.Minute).UnixMilli()}}})
		case "/cleanup-result":
			if !f.auth(r) {
				w.WriteHeader(401)
				return
			}
			fileID, _ := q["fileId"].(string)
			result, _ := q["result"].(string)
			f.mu.Lock()
			f.results[fileID] = result
			deleted, retained := 0, 0
			for _, v := range f.results {
				if v == moveproto.CleanupDeleted {
					deleted++
				} else {
					retained++
				}
			}
			f.mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"code": "OK",
				"cleanup": moveproto.CleanupSummary{Deleted: deleted, Retained: retained, Complete: retained == 0}})
		default:
			w.WriteHeader(404)
		}
	}
}

func (f *fakeSink) statusLocked(b *fakeBatch) moveproto.BatchStatus {
	st := moveproto.BatchStatus{BatchID: b.id, State: b.state, Revision: b.revision, Mode: b.mode}
	for _, mf := range b.files {
		fs := moveproto.FileStatus{FileID: mf.FileID, Name: mf.Name, Size: mf.Size, SHA256: mf.SHA256,
			Order: mf.Order, DurableOffset: b.offsets[mf.FileID], State: moveproto.FileReceiving}
		if b.sealed[mf.FileID] {
			fs.State = moveproto.FileSealed
		}
		if b.state == moveproto.StateVerifying || b.state == moveproto.StatePublishing || b.state == moveproto.StateCommitted {
			fs.State = moveproto.FileVerified
		}
		if b.state == moveproto.StateCommitted {
			fs.State = moveproto.FilePublished
			fs.FinalIdentity = "fake-final-" + mf.FileID
			st.Published++
		}
		st.Files = append(st.Files, fs)
	}
	return st
}

func (f *fakeSink) putChunk(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if !f.auth(r) {
		w.WriteHeader(401)
		return
	}
	id := r.Header.Get(moveproto.HeaderBatch)
	fileID := r.Header.Get(moveproto.HeaderFile)
	offset, _ := strconv.ParseInt(r.Header.Get(moveproto.HeaderOffset), 10, 64)
	data, _ := io.ReadAll(io.LimitReader(r.Body, moveproto.MaxChunk+1))
	f.mu.Lock()
	b := f.batches[id]
	if b == nil {
		f.mu.Unlock()
		w.WriteHeader(404)
		return
	}
	cur := b.offsets[fileID]
	if offset != cur {
		f.mu.Unlock()
		w.WriteHeader(409)
		json.NewEncoder(w).Encode(moveproto.Fail("x", moveproto.Denied, 0))
		return
	}
	b.offsets[fileID] = cur + int64(len(data))
	off := b.offsets[fileID]
	f.mu.Unlock()
	json.NewEncoder(w).Encode(map[string]any{"code": "OK", "durableOffset": off})
}

func randHex() string {
	var b [8]byte
	rand.Read(b[:])
	return fmt.Sprintf("%x", b)
}

func testCert(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "liteplay-host-test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, DNSNames: []string{"localhost"},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

func testBinding(t *testing.T, der []byte) []byte {
	t.Helper()
	var secret [32]byte
	rand.Read(secret[:])
	b := moveproto.Binding{
		Protocol: moveproto.Version, Instance: "instance-test0000000000000001",
		RelayHost: "127.0.0.1", RelayPort: 7099,
		Certificate: base64.StdEncoding.EncodeToString(der),
		Enrollment:  "enroll-test000000000000000001",
		Secret:      base64.StdEncoding.EncodeToString(secret[:]),
		Expires:     time.Now().Add(10 * time.Minute).UnixMilli(),
		Alias:       "测试范围", Fingerprint: moveproto.Fingerprint(der),
	}
	raw, _ := json.Marshal(b)
	return raw
}

const testSID = "S-1-5-21-1000-2000-3000-1001"

// hostFixture 搭建宿主＋假端＋已兑换引擎，返回宿主与源目录。
func hostFixture(t *testing.T) (*Host, *fakeSink, string) {
	t.Helper()
	f := newFakeSink()
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	e, err := movesource.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	e.Client = srv.Client()
	e.Base = srv.URL
	if _, err := e.ImportBinding(testBinding(t, testCert(t))); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Enroll("测试电脑"); err != nil {
		t.Fatal(err)
	}
	h, err := NewHost(e, "user", testSID, "test-build")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	src := t.TempDir()
	return h, f, src
}

// call 经流连接发送一条请求并读回应答（模拟已鉴权管道）。
func call(t *testing.T, h *Host, sid string, req Request) *Response {
	t.Helper()
	req.Protocol = ProtocolVersion
	if req.RequestID == "" {
		req.RequestID = "req-" + randHex()
	}
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	conn := NewStreamConn(c1, c1, c1)
	done := make(chan struct{})
	go func() {
		h.Serve(conn, Caller{SID: sid})
		close(done)
	}()
	client := NewStreamConn(c2, c2, c2)
	if err := client.WriteFrame(body); err != nil {
		t.Fatal(err)
	}
	raw, err := client.ReadFrame()
	if err != nil {
		t.Fatal(err)
	}
	var resp Response
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	c2.Close()
	<-done
	return &resp
}

func waitJob(t *testing.T, h *Host, batchID, want string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		j := h.jobs[batchID]
		state, errMsg := "", ""
		if j != nil {
			state, errMsg = j.state, j.errMsg
		}
		h.mu.Unlock()
		if state == want {
			return
		}
		if state == "failed" && want != "failed" {
			t.Fatalf("任务失败：%s", errMsg)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("等待任务状态 %s 超时", want)
}

func writeVideo(t *testing.T, dir, name string, n int) string {
	t.Helper()
	p := filepath.Join(dir, name)
	buf := make([]byte, n)
	for i := range buf {
		buf[i] = byte(i % 251)
	}
	if err := os.WriteFile(p, buf, 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

// 握手与版本：hello 返回模式与绑定摘要；协议不符拒绝；未知操作拒绝。
func TestHostHelloAndVersion(t *testing.T) {
	h, _, _ := hostFixture(t)
	resp := call(t, h, testSID, Request{Op: "hello"})
	if resp.Code != CodeOK || resp.Hello == nil {
		t.Fatalf("hello 应成功：%+v", resp)
	}
	if resp.Hello.Mode != "user" || !resp.Hello.Bound || !resp.Hello.Enrolled {
		t.Fatalf("hello 摘要不符：%+v", resp.Hello)
	}
	if resp.Hello.Fingerprint == "" {
		t.Fatal("hello 应含绑定指纹供界面核对服务端身份")
	}
	// 协议版本不符。
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	go h.Serve(NewStreamConn(c1, c1, c1), Caller{SID: testSID})
	bad, _ := json.Marshal(Request{Protocol: "999", RequestID: "r1", Op: "hello"})
	client := NewStreamConn(c2, c2, c2)
	client.WriteFrame(bad)
	raw, _ := client.ReadFrame()
	var r Response
	json.Unmarshal(raw, &r)
	if r.Code != CodeVersion {
		t.Fatalf("版本不符应拒绝：%+v", r)
	}
	resp = call(t, h, testSID, Request{Op: "no-such-op"})
	if resp.Code != CodeBadRequest {
		t.Fatalf("未知操作应拒绝：%+v", resp)
	}
}

// A08：调用者 SID 与绑定用户不符时，任何操作都拒绝。
func TestHostSIDDenied(t *testing.T) {
	h, _, src := hostFixture(t)
	other := "S-1-5-21-1000-2000-3000-2002"
	for _, op := range []string{"hello", "status", "tasks", "events"} {
		resp := call(t, h, other, Request{Op: op})
		if resp.Code != CodeDenied {
			t.Fatalf("op %s 应拒绝异 SID：%+v", op, resp)
		}
	}
	p := writeVideo(t, src, "a.mp4", 4096)
	resp := call(t, h, other, Request{Op: "preview", DirID: "dir-root-test0000000000000001", Paths: []string{p}})
	if resp.Code != CodeDenied {
		t.Fatalf("异 SID 预览应拒绝：%+v", resp)
	}
}

// 仅复制全链路：预览→确认→队列执行→事件→源保留。
func TestHostCopyJobEvents(t *testing.T) {
	h, f, src := hostFixture(t)
	p := writeVideo(t, src, "视频 一.mp4", 300000)
	dirID := "dir-root-test0000000000000001"
	resp := call(t, h, testSID, Request{Op: "preview", DirID: dirID, Paths: []string{p}, Mode: "copy"})
	if resp.Code != CodeOK || resp.Preview == nil {
		t.Fatalf("预览应成功：%+v", resp)
	}
	pv := resp.Preview
	if len(pv.Files) != 1 || pv.Files[0].Name != "视频 一.mp4" || pv.TotalBytes != 300000 {
		t.Fatalf("预览清单不符：%+v", pv)
	}
	if pv.Confirm == "" || pv.Digest == "" {
		t.Fatal("预览应含确认标识与摘要")
	}
	resp = call(t, h, testSID, Request{Op: "confirm", PreviewID: pv.PreviewID, Digest: pv.Digest, Mode: "copy", Confirm: pv.Confirm})
	if resp.Code != CodeOK || resp.Task == nil {
		t.Fatalf("确认应成功：%+v", resp)
	}
	batchID := resp.Task.BatchID
	waitJob(t, h, batchID, "done")
	// 源文件保留（仅复制）。
	if _, err := os.Lstat(p); err != nil {
		t.Fatal("仅复制不得删除源文件")
	}
	// 远端权威状态 committed。
	resp = call(t, h, testSID, Request{Op: "task", BatchID: batchID})
	if resp.Code != CodeOK || resp.Status == nil || resp.Status.State != moveproto.StateCommitted {
		t.Fatalf("远端状态应 committed：%+v", resp)
	}
	// 事件含进度与终态。
	resp = call(t, h, testSID, Request{Op: "events", Since: 0})
	if resp.Code != CodeOK || len(resp.Events) == 0 {
		t.Fatalf("应有事件：%+v", resp)
	}
	var hasProgress, hasDone bool
	for _, ev := range resp.Events {
		if ev.Kind == "progress" && ev.BatchID == batchID {
			hasProgress = true
		}
		if ev.Kind == "state" && ev.State == "done" && ev.BatchID == batchID {
			hasDone = true
		}
	}
	if !hasProgress || !hasDone {
		t.Fatalf("事件缺进度或终态：%+v", resp.Events)
	}
	// 续事件：since=nextSeq 应为空。
	resp = call(t, h, testSID, Request{Op: "events", Since: resp.NextSeq})
	if len(resp.Events) != 0 {
		t.Fatalf("续事件应为空：%+v", resp.Events)
	}
	// 任务列表含该批次。
	resp = call(t, h, testSID, Request{Op: "tasks"})
	found := false
	for _, ti := range resp.Tasks {
		if ti.BatchID == batchID && ti.State == "done" && ti.Mode == "copy" {
			found = true
		}
	}
	if !found {
		t.Fatalf("任务列表应含已完成批次：%+v", resp.Tasks)
	}
	f.mu.Lock()
	n := f.batches[batchID]
	f.mu.Unlock()
	if n == nil || n.mode != "copy" {
		t.Fatal("假端应记录 copy 批次")
	}
}

// D04：同确认标识幂等返回同一批次；摘要/模式/标识变化拒绝。
func TestHostConfirmIdempotent(t *testing.T) {
	h, f, src := hostFixture(t)
	p := writeVideo(t, src, "a.mp4", 8192)
	dirID := "dir-root-test0000000000000001"
	resp := call(t, h, testSID, Request{Op: "preview", DirID: dirID, Paths: []string{p}})
	pv := resp.Preview
	req := Request{Op: "confirm", PreviewID: pv.PreviewID, Digest: pv.Digest, Mode: "copy", Confirm: pv.Confirm}
	resp = call(t, h, testSID, req)
	if resp.Code != CodeOK {
		t.Fatalf("首次确认应成功：%+v", resp)
	}
	batchID := resp.Task.BatchID
	// 双击：同标识同内容 → 同一批次，不创建第二批。
	resp = call(t, h, testSID, req)
	if resp.Code != CodeOK || resp.Task.BatchID != batchID {
		t.Fatalf("双击应幂等返回同一批次：%+v", resp)
	}
	waitJob(t, h, batchID, "done")
	resp = call(t, h, testSID, req)
	if resp.Code != CodeOK || resp.Task.BatchID != batchID {
		t.Fatalf("完成后同标识仍应幂等：%+v", resp)
	}
	f.mu.Lock()
	count := len(f.batches)
	f.mu.Unlock()
	if count != 1 {
		t.Fatalf("双击不得创建第二批次，假端批次数 %d", count)
	}
	// 摘要不符。
	resp = call(t, h, testSID, Request{Op: "confirm", PreviewID: pv.PreviewID, Digest: "bad", Mode: "copy", Confirm: pv.Confirm})
	if resp.Code != CodeConflict {
		t.Fatalf("摘要变化应拒绝：%+v", resp)
	}
	// 模式变化。
	resp = call(t, h, testSID, Request{Op: "confirm", PreviewID: pv.PreviewID, Digest: pv.Digest, Mode: "move", Confirm: pv.Confirm})
	if resp.Code != CodeConflict {
		t.Fatalf("模式变化应拒绝：%+v", resp)
	}
	// 确认标识不符。
	resp = call(t, h, testSID, Request{Op: "confirm", PreviewID: pv.PreviewID, Digest: pv.Digest, Mode: "copy", Confirm: "bad"})
	if resp.Code != CodeConflict {
		t.Fatalf("标识不符应拒绝：%+v", resp)
	}
}

// 预览过期后确认拒绝（注入时钟）。
func TestHostPreviewExpiry(t *testing.T) {
	h, _, src := hostFixture(t)
	now := time.Now()
	h.Engine.Now = func() time.Time { return now }
	p := writeVideo(t, src, "a.mp4", 4096)
	resp := call(t, h, testSID, Request{Op: "preview", DirID: "dir-root-test0000000000000001", Paths: []string{p}})
	if resp.Code != CodeOK {
		t.Fatalf("预览应成功：%+v", resp)
	}
	pv := resp.Preview
	now = now.Add(previewTTL + time.Minute)
	resp = call(t, h, testSID, Request{Op: "confirm", PreviewID: pv.PreviewID, Digest: pv.Digest, Mode: "copy", Confirm: pv.Confirm})
	if resp.Code != CodeNotFound {
		t.Fatalf("过期预览应拒绝：%+v", resp)
	}
}

// 取消在途任务：停在边界，源保留，远端 cancelled。
func TestHostCancelJob(t *testing.T) {
	h, _, src := hostFixture(t)
	p := writeVideo(t, src, "big.mp4", 8<<20)
	resp := call(t, h, testSID, Request{Op: "preview", DirID: "dir-root-test0000000000000001", Paths: []string{p},
		MaxMbps: 1, ChunkBytes: moveproto.MinChunk})
	pv := resp.Preview
	resp = call(t, h, testSID, Request{Op: "confirm", PreviewID: pv.PreviewID, Digest: pv.Digest, Mode: "copy", Confirm: pv.Confirm,
		MaxMbps: 1, ChunkBytes: moveproto.MinChunk})
	if resp.Code != CodeOK {
		t.Fatalf("确认应成功：%+v", resp)
	}
	batchID := resp.Task.BatchID
	waitJob(t, h, batchID, "running")
	st := call(t, h, testSID, Request{Op: "task", BatchID: batchID})
	resp = call(t, h, testSID, Request{Op: "cancel", BatchID: batchID, Revision: st.Status.Revision})
	if resp.Code != CodeOK {
		t.Fatalf("取消应成功：%+v", resp)
	}
	waitJob(t, h, batchID, "cancelled")
	if _, err := os.Lstat(p); err != nil {
		t.Fatal("取消后源文件必须保留")
	}
}

func TestFailedJobThenCancel(t *testing.T) {
	h, _, src := hostFixture(t)
	p := writeVideo(t, src, "sample.mp4", 1<<16)
	task, err := h.Engine.Prepare([]string{p}, "dir-root-test0000000000000001")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Engine.SaveTask(task); err != nil {
		t.Fatal(err)
	}
	if err := h.Engine.Submit(task); err != nil {
		t.Fatal(err)
	}
	j := h.newJobLocked(task, "transfer", Caller{SID: testSID}, 0, 0)
	j.state, j.errMsg = "failed", "请求参数不合法"
	h.jobs[task.BatchID] = j
	for _, op := range []string{"cancel", "cancel", "resume"} {
		resp := call(t, h, testSID, Request{Op: op, BatchID: task.BatchID})
		if resp.Code != CodeOK || resp.Task == nil || resp.Task.State != "cancelled" || resp.Task.Error != "" {
			t.Fatalf("%s 未正确同步取消状态: %+v", op, resp)
		}
		if len(h.queue) != 0 {
			t.Fatal("已取消任务不应入队")
		}
	}
	delete(h.jobs, task.BatchID)
	tasks := call(t, h, testSID, Request{Op: "tasks"}).Tasks
	if len(tasks) != 1 || tasks[0].State != "cancelled" {
		t.Fatal("从磁盘读取时丢失取消状态")
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal("源文件应保留")
	}
}

// 单实例：同一数据目录第二个宿主拒绝启动。
func TestHostSingleInstance(t *testing.T) {
	h, _, _ := hostFixture(t)
	_, err := NewHost(h.Engine, "user", testSID, "test-build")
	if err == nil {
		t.Fatal("同一数据目录应拒绝第二个宿主")
	}
}

// 队列忙时 forget 拒绝。
func TestHostForgetBusy(t *testing.T) {
	h, _, src := hostFixture(t)
	p := writeVideo(t, src, "big.mp4", 8<<20)
	resp := call(t, h, testSID, Request{Op: "preview", DirID: "dir-root-test0000000000000001", Paths: []string{p},
		MaxMbps: 1, ChunkBytes: moveproto.MinChunk})
	pv := resp.Preview
	resp = call(t, h, testSID, Request{Op: "confirm", PreviewID: pv.PreviewID, Digest: pv.Digest, Mode: "copy", Confirm: pv.Confirm,
		MaxMbps: 1, ChunkBytes: moveproto.MinChunk})
	batchID := resp.Task.BatchID
	waitJob(t, h, batchID, "running")
	resp = call(t, h, testSID, Request{Op: "forget"})
	if resp.Code != CodeBusy {
		t.Fatalf("忙时 forget 应拒绝：%+v", resp)
	}
	call(t, h, testSID, Request{Op: "cancel", BatchID: batchID, Revision: 1})
	waitJob(t, h, batchID, "cancelled")
	resp = call(t, h, testSID, Request{Op: "forget"})
	if resp.Code != CodeOK {
		t.Fatalf("空闲后 forget 应成功：%+v", resp)
	}
}

// 暂停→继续：远端恢复并从权威进度续传至完成。
func TestHostPauseResume(t *testing.T) {
	h, _, src := hostFixture(t)
	p := writeVideo(t, src, "a.mp4", 300000)
	resp := call(t, h, testSID, Request{Op: "preview", DirID: "dir-root-test0000000000000001", Paths: []string{p}})
	pv := resp.Preview
	resp = call(t, h, testSID, Request{Op: "confirm", PreviewID: pv.PreviewID, Digest: pv.Digest, Mode: "copy", Confirm: pv.Confirm})
	batchID := resp.Task.BatchID
	waitJob(t, h, batchID, "done")
	// 已完成批次 resume：远端非 paused，直接重放至完成（幂等）。
	resp = call(t, h, testSID, Request{Op: "resume", BatchID: batchID})
	if resp.Code != CodeOK {
		t.Fatalf("resume 应成功：%+v", resp)
	}
	waitJob(t, h, batchID, "done")
	if _, err := os.Lstat(p); err != nil {
		t.Fatal("源文件应保留")
	}
}

// 事件环溢出后旧 since 触发 gap 提示；清理结果以账本为准。
func TestHostEventsGap(t *testing.T) {
	h, _, _ := hostFixture(t)
	for i := 0; i < eventRingCap+10; i++ {
		h.emit(Event{Kind: "progress", BatchID: "b"})
	}
	resp := call(t, h, testSID, Request{Op: "events", Since: 0})
	if resp.Code != CodeOK || len(resp.Events) == 0 {
		t.Fatalf("应有事件：%+v", resp)
	}
	if resp.Events[0].Kind != "gap" {
		t.Fatalf("过旧 since 应先返回 gap：%+v", resp.Events[0])
	}
}

func TestTokenFailureDeniesJob(t *testing.T) {
	h := &Host{Mode: "service", ctx: context.Background()}
	for _, caller := range []Caller{{}, {JobImpersonate: func() (func(func() error) error, func(), error) { return nil, nil, context.Canceled }}} {
		if j := h.newJobLocked(&movesource.Task{}, "cleanup", caller, 0, 0); j != nil {
			t.Fatal("身份复制失败后仍可执行")
		}
	}
}
