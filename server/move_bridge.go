package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"liteplay/server/internal/moveproto"
	"liteplay/server/internal/movesink"
)

// 仅在监督进程传入的专用 socketpair 上使用。两端都不监听地址。
// 管理动作与公网请求使用不同字段，外部请求的路径或头不能指定管理动作。
type moveBridge struct {
	conn      net.Conn
	mu        sync.Mutex
	done      chan struct{}
	once      sync.Once
	localBusy func() bool
}
type moveFrame struct {
	Vault         *movesink.VaultRequest `json:",omitempty"`
	RelayIdentity string
	Admin         string
	Settings      adminMoveRequest
	Public        *moveproto.Binding
	Method, Path  string
	Headers       http.Header
	Length        int64
	Playing       bool
}
type vaultAnswer struct {
	Free              int64
	OK, Missing, File bool
}
type vaultCall func(movesink.VaultRequest) (*os.File, int64, error)

func (m *moveService) vault(req movesink.VaultRequest) (*os.File, int64, error) {
	b := m.bridge
	if b == nil {
		return nil, 0, errMoveFrame
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.conn
	c.SetDeadline(time.Now().Add(15 * time.Second))
	var a vaultAnswer
	if sendMeta(c, moveFrame{Vault: &req, Playing: m.playing()}) != nil || readMeta(c, &a) != nil {
		b.close()
		return nil, 0, errMoveFrame
	}
	if !a.OK {
		if a.Missing {
			return nil, 0, os.ErrNotExist
		}
		return nil, 0, os.ErrPermission
	}
	if a.File {
		f, e := readVaultFile(c)
		if e != nil {
			b.close()
		}
		return f, a.Free, e
	}
	return nil, a.Free, nil
}

type moveAnswer struct {
	Status   int
	Download bool
	Length   int
}

const maxMoveReply = 4 << 20

var errMoveFrame = errors.New("搬移助手通信异常")

func inheritedMoveConn() (net.Conn, error) {
	fd, err := strconv.Atoi(os.Getenv("LITEPLAY_MOVE_FD"))
	if err != nil || fd < 3 {
		return nil, errMoveFrame
	}
	f := os.NewFile(uintptr(fd), "move-channel")
	if f == nil {
		return nil, errMoveFrame
	}
	defer f.Close()
	c, err := net.FileConn(f)
	if err != nil {
		return nil, errMoveFrame
	}
	if _, ok := c.(*net.UnixConn); !ok {
		c.Close()
		return nil, errMoveFrame
	}
	return c, nil
}

func sendMeta(w io.Writer, v any) error {
	data, err := json.Marshal(v)
	if err != nil || len(data) > 65536 {
		return errMoveFrame
	}
	if err = binary.Write(w, binary.BigEndian, uint32(len(data))); err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}
func readMeta(r io.Reader, v any) error {
	var size uint32
	if err := binary.Read(r, binary.BigEndian, &size); err != nil {
		return err
	}
	if size == 0 || size > 65536 {
		return errMoveFrame
	}
	b := make([]byte, size)
	if _, err := io.ReadFull(r, b); err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func (b *moveBridge) close() { b.once.Do(func() { close(b.done); b.conn.Close() }) }
func (m *moveService) playing() bool {
	m.mu.Lock()
	fn := m.busyProbe
	m.mu.Unlock()
	return m.bridge.localBusy != nil && m.bridge.localBusy() || fn != nil && fn()
}

func newMoveProxy(conn net.Conn, relayDir string, busy func() bool) *moveService {
	b := &moveBridge{conn: conn, done: make(chan struct{}), localBusy: busy}
	m := &moveService{bridge: b, relayDir: relayDir}
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-b.done:
				return
			case <-tick.C:
				if b.mu.TryLock() {
					_, _, err := b.exchange(moveFrame{Playing: m.playing()}, http.NoBody)
					b.mu.Unlock()
					if err != nil {
						b.close()
						return
					}
				}
			}
		}
	}()
	return m
}

// 助手鉴权、检查额度后才请求正文。传输字节数独立成帧，断流仍按实际读取结算。
func (b *moveBridge) exchange(q moveFrame, body io.Reader) (moveAnswer, []byte, error) {
	c := b.conn
	c.SetDeadline(time.Now().Add(90 * time.Second))
	var a moveAnswer
	if err := sendMeta(c, q); err != nil {
		return a, nil, err
	}
	if err := readMeta(c, &a); err != nil {
		return a, nil, err
	}
	if a.Status == 100 {
		if q.Length < 0 || q.Length > moveproto.MaxChunk {
			return a, nil, errMoveFrame
		}
		buf := make([]byte, int(q.Length))
		n, _ := io.ReadFull(body, buf)
		if err := binary.Write(c, binary.BigEndian, uint32(n)); err != nil {
			return a, nil, err
		}
		if n > 0 {
			if _, err := c.Write(buf[:n]); err != nil {
				return a, nil, err
			}
		}
		if err := readMeta(c, &a); err != nil {
			return a, nil, err
		}
	}
	if a.Length < 0 || a.Length > maxMoveReply || a.Status < 200 || a.Status > 599 {
		return a, nil, errMoveFrame
	}
	data := make([]byte, a.Length)
	_, err := io.ReadFull(c, data)
	return a, data, err
}

// 仅由本机中转监督逻辑发起。外部请求无法设置 RelayIdentity。
func (m *moveService) bindRelay(broker, origin []byte) error {
	digest := sha256.New()
	digest.Write(broker)
	digest.Write(origin)
	key := hex.EncodeToString(digest.Sum(nil))
	if m.bridge == nil {
		return m.sink.BindRelay(key)
	}
	b := m.bridge
	b.mu.Lock()
	defer b.mu.Unlock()
	a, _, err := b.exchange(moveFrame{RelayIdentity: key}, http.NoBody)
	if err != nil || a.Status != 204 {
		b.close()
		return errMoveFrame
	}
	return nil
}

func (m *moveService) forward(w http.ResponseWriter, r *http.Request, op string, req adminMoveRequest) {
	b := m.bridge
	q := moveFrame{Admin: op, Settings: req}
	if op != "" {
		if op == "move-status" || op == "move-enroll" {
			q.Public = m.relayBinding()
		}
	} else {
		if !strings.HasPrefix(r.URL.Path, moveproto.Root+"/") || r.URL.RawQuery != "" || r.URL.RawPath != "" || r.Header.Get("Origin") != "" || r.Header.Get("Cookie") != "" || len(r.TransferEncoding) != 0 || r.Header.Get("Content-Encoding") != "" {
			fail(w, 403)
			return
		}
		max := int64(moveproto.MaxControlBytes)
		if r.URL.Path == moveproto.Root+"/chunk" && r.Method == "PUT" {
			max = moveproto.MaxChunk
		}
		if r.ContentLength < 0 || r.ContentLength > max {
			fail(w, 400)
			return
		}
		if r.URL.Path != moveproto.Root+"/enroll" && (len(r.Header.Values("Authorization")) != 1 || len(r.Header.Get("Authorization")) != 50) {
			fail(w, 401)
			return
		}
		q.Method, q.Path, q.Length = r.Method, r.URL.Path, r.ContentLength
		q.Headers = make(http.Header)
		for _, name := range []string{"Authorization", moveproto.HeaderBatch, moveproto.HeaderFile, moveproto.HeaderEpoch, moveproto.HeaderOffset, moveproto.HeaderLength, moveproto.HeaderSHA256} {
			values := r.Header.Values(name)
			if len(values) > 1 || len(r.Header.Get(name)) > 256 {
				fail(w, 400)
				return
			}
			if len(values) == 1 {
				q.Headers.Set(name, values[0])
			}
		}
		if len(q.Path) > 100 || len(q.Method) > 8 {
			fail(w, 404)
			return
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if r.Context().Err() != nil {
		return
	}
	q.Playing = m.playing()
	a, data, err := b.exchange(q, r.Body)
	if err != nil {
		b.close()
		fail(w, 503)
		return
	}
	if a.Download {
		w.Header().Set("Content-Disposition", `attachment; filename="liteplay-binding.lpmove"`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(a.Status)
	if len(data) > 0 {
		w.Write(data)
	}
}

type moveReply struct {
	headers http.Header
	status  int
	bytes.Buffer
}

func (w *moveReply) Header() http.Header  { return w.headers }
func (w *moveReply) WriteHeader(code int) { w.status = code }
func (w *moveReply) Write(p []byte) (int, error) {
	if w.Len()+len(p) > maxMoveReply {
		w.status = 500
		return 0, errMoveFrame
	}
	return w.Buffer.Write(p)
}

type moveBody struct {
	c       net.Conn
	left    int64
	started bool
}

func (b *moveBody) Read(p []byte) (int, error) {
	if !b.started {
		b.started = true
		if err := sendMeta(b.c, moveAnswer{Status: 100}); err != nil {
			return 0, err
		}
		var n uint32
		if err := binary.Read(b.c, binary.BigEndian, &n); err != nil {
			return 0, err
		}
		if int64(n) > b.left {
			return 0, errMoveFrame
		}
		b.left = int64(n)
	}
	if b.left == 0 {
		return 0, io.EOF
	}
	n, err := b.c.Read(p[:min(int64(len(p)), b.left)])
	b.left -= int64(n)
	return n, err
}

func serveMoveBridge(c net.Conn, m *moveService, valid func() bool) error {
	defer c.Close()
	var playing atomic.Bool
	m.SetBusyProbe(playing.Load)
	gate := &access{move: m}
	for {
		var q moveFrame
		c.SetDeadline(time.Now().Add(100 * time.Second))
		if err := readMeta(c, &q); err != nil {
			return err
		}
		if !valid() || q.Length < 0 || q.Length > moveproto.MaxChunk {
			return errMoveFrame
		}
		playing.Store(q.Playing)
		if q.Vault != nil {
			if q.Length != 0 || serveVault(c, m, *q.Vault) != nil {
				return errMoveFrame
			}
			continue
		}
		w := &moveReply{headers: make(http.Header), status: 200}
		switch {
		case q.RelayIdentity != "":
			if err := m.sink.BindRelay(q.RelayIdentity); err != nil {
				return err
			}
			w.status = 204
		case q.Admin != "":
			m.public = q.Public
			gate.moveAdmin(w, &http.Request{}, q.Admin, q.Settings)
			m.public = nil
		case q.Path != "":
			body := &moveBody{c: c, left: q.Length}
			r := &http.Request{Method: q.Method, URL: &url.URL{Path: q.Path}, Header: q.Headers, ContentLength: q.Length, Body: io.NopCloser(body)}
			gate.serveMove(w, r)
			if body.started && body.left != 0 {
				return errMoveFrame
			}
		default:
			w.status = 204
		}
		if err := sendMeta(c, moveAnswer{Status: w.status, Download: w.headers.Get("Content-Disposition") != "", Length: w.Len()}); err != nil {
			return err
		}
		if w.Len() > 0 {
			if _, err := c.Write(w.Bytes()); err != nil {
				return err
			}
		}
	}
}
