package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"liteplay/server/internal/moveproto"
	"liteplay/server/internal/relay"
)

// The panel and the player share only user-owned state. Root never receives
// the binding or opens the remote configuration.
type remoteConfig struct {
	Link    relay.Link
	Enabled bool
	Limit   int64
}
type remoteInfo struct {
	lan         string
	Port        int `json:"Port,omitempty"`
	IP          string
	Certificate []byte
	meter       *remoteMeter
}
type remoteStatus struct {
	Online, Local bool
	Updated, Used int64
	Month         string
}

func putPrivate(name string, obj any) error {
	f, err := os.CreateTemp(filepath.Dir(name), ".remote-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(obj)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}
func (c remoteConfig) valid() bool {
	ip, err := netip.ParseAddr(c.Link.IP)
	if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() || c.Limit < 1 || c.Limit > 1000 {
		return false
	}
	_, err = c.Link.TLS()
	return err == nil
}
func (p *panel) remoteSettings(w http.ResponseWriter, r *http.Request, save bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	dir := filepath.Dir(p.passwordFile)
	path := filepath.Join(dir, "remote.json")
	var cfg remoteConfig
	raw, _ := os.ReadFile(path)
	if json.Unmarshal(raw, &cfg) != nil || !cfg.valid() {
		cfg = remoteConfig{Limit: 10}
	}
	if save {
		var q struct {
			Link    *relay.Link
			Enabled bool
			Limit   int64
		}
		if !panelDecode(w, r, &q) {
			fail(w, 400)
			return
		}
		if q.Link != nil {
			cfg.Link = *q.Link
		}
		cfg.Enabled = q.Enabled
		cfg.Limit = q.Limit
		if !cfg.valid() {
			fail(w, 400)
			return
		}
		if putPrivate(path, cfg) != nil {
			fail(w, 500)
			return
		}
	}
	var state remoteStatus
	b, _ := os.ReadFile(filepath.Join(dir, "remote-status.json"))
	json.Unmarshal(b, &state)
	if save || time.Now().Unix()-state.Updated > 35 {
		state.Online = false
		state.Local = false
	}
	reply(w, 200, map[string]any{"port": cfg.Link.RelayPort(), "enabled": cfg.Enabled, "bound": cfg.valid(), "online": cfg.Enabled && state.Online, "local": state.Local, "used": state.Used, "limit": cfg.Limit})
}

type remoteMeter struct {
	sync.Mutex
	dir        string
	state      remoteStatus
	limit      int64
	device     int64
	stream     chan struct{}
	probe      string
	nextProbe  time.Time
	traffic    playMeter
	requests   [30]remoteRequests
	readKey    string
	readDevice int64
	readNumber uint64
}

// Native players may issue the next Range before closing the previous one.
// Replace that device's old transfer, but do not displace another device.
func (m *remoteMeter) begin(id int64) (chan struct{}, bool) {
	done, status := m.beginRead(id, "")
	return done, status == 0
}

var readHeader = regexp.MustCompile(`^([a-zA-Z0-9_-]{22})\.([1-9][0-9]{0,15})$`)

// Reject a late retry from the same playback before it can displace a
// newer seek. Legacy clients retain the original single-stream semantics.
func (m *remoteMeter) beginRead(id int64, header string) (chan struct{}, int) {
	m.Lock()
	defer m.Unlock()
	if m.stream != nil && m.device != id {
		return nil, 429
	}
	if header != "" {
		parts := readHeader.FindStringSubmatch(header)
		if parts == nil {
			return nil, 400
		}
		number, _ := strconv.ParseUint(parts[2], 10, 64)
		if m.readDevice == id && m.readKey == parts[1] && number <= m.readNumber {
			return nil, 409
		}
		m.readDevice, m.readKey, m.readNumber = id, parts[1], number
	}
	if m.stream != nil {
		close(m.stream)
	}
	m.recordRequest(time.Now().Unix(), m.stream != nil)
	m.stream = make(chan struct{})
	m.device = id
	return m.stream, 0
}
func (m *remoteMeter) end(done chan struct{}) {
	m.Lock()
	defer m.Unlock()
	if m.stream == done {
		m.stream = nil
	}
}

func (m *remoteMeter) persist() error {
	m.state.Updated = time.Now().Unix()
	return putPrivate(filepath.Join(m.dir, "remote-status.json"), m.state)
}
func (m *remoteMeter) month() {
	month := time.Now().Format("2006-01")
	if m.state.Month != month {
		m.state.Month = month
		m.state.Used = 0
	}
}
func (m *remoteMeter) consume(n int64) bool {
	m.Lock()
	defer m.Unlock()
	m.month()
	if m.state.Used+n > m.limit {
		return false
	}
	old := m.state.Used
	m.state.Used += n
	if (old>>22) != (m.state.Used>>22) && m.persist() != nil {
		return false
	}
	return true
}

type countedStream struct {
	http.ResponseWriter
	meter *remoteMeter
}

func (w countedStream) Write(b []byte) (int, error) {
	if !w.meter.consume(int64(len(b))) {
		return 0, errors.New("quota")
	}
	return w.ResponseWriter.Write(b)
}

// This handler never passes through localHTTP, pairing, management or
// arbitrary URLs. Only paired native players may access library data.
func (a *access) playbackOnly(addr string, m *remoteMeter) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Host != addr || r.Header.Get("Origin") != "" || r.Header.Get("Cookie") != "" || r.URL.IsAbs() || r.URL.RawPath != "" {
			fail(w, 403)
			return
		}
		path := r.URL.Path
		// 搬移在白名单之前精确分发：独立鉴权、独立计量，
		// 不放宽播放白名单，也不进入播放流锁与计数。
		// 兑换使用一次性证明，不带 Authorization，因此分发先于凭据检查。
		if path == moveproto.DesktopPairPath && m != nil && a.move != nil {
			a.desktopPairs.wait(w, r, moveproto.DesktopCode)
			return
		}
		if path == moveproto.PlayerPairPath && m != nil {
			// Only a credential-free waiting connection. Approval stays on the LAN.
			a.viewPairs.wait(w, r, moveproto.PlayerCode)
			return
		}
		if path == moveproto.Root+"/pair" {
			if m == nil || a.move == nil {
				fail(w, 404)
				return
			}
			a.move.waitForApproval(w, r)
			return
		}
		if strings.HasPrefix(path, moveproto.Root+"/") {
			a.serveMove(w, r)
			return
		}
		if r.Header.Get("Authorization") == "" {
			fail(w, 403)
			return
		}
		if path == "/probe" && m != nil && r.Method == "GET" && r.URL.RawQuery == "" {
			m.sendProbe(w, r)
			return
		}
		stream := strings.HasPrefix(path, "/stream/")
		progress := strings.HasPrefix(path, "/progress/")
		ok := r.Method == "GET" && (path == "/folders" || path == "/continue" || progress || stream) || stream && r.Method == "HEAD" || progress && r.Method == "PUT"
		ok = ok || (r.Method == "PUT" && strings.HasPrefix(path, "/trash/") && variantID.MatchString(strings.TrimPrefix(path, "/trash/")))
		if !ok || strings.Contains(path, "..") || strings.Contains(r.Header.Get("Range"), ",") {
			fail(w, 403)
			return
		}
		id, stop, err := a.authorize(r)
		if err != nil {
			fail(w, 401)
			return
		}
		if m != nil {
			if stream && r.Method == "GET" {
				if !m.consume(1) {
					fail(w, 429)
					return
				}
				done, status := m.beginRead(id, r.Header.Get("X-LitePlay-Read"))
				if status != 0 {
					fail(w, status)
					return
				}
				defer m.end(done)
				w = guardedWriter{w, done}
				w = &measuredResponse{ResponseWriter: w, meter: &m.traffic, now: time.Now, success: true}
			}
			w = countedStream{w, m}
		}
		a.servePlayback(w, r, id, stop)
	})
}

type reverseListener struct {
	ctx   context.Context
	conns chan net.Conn
}

func (l *reverseListener) Addr() net.Addr { return &net.TCPAddr{} }
func (l *reverseListener) Close() error   { return nil }
func (l *reverseListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.ctx.Done():
		return nil, net.ErrClosed
	}
}
func remoteServer(handler http.Handler) *http.Server {
	return &http.Server{Handler: handler, ReadHeaderTimeout: 7 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 70 * time.Second, MaxHeaderBytes: 16384, ErrorLog: log.New(io.Discard, "", 0)}
}
func remoteIdentity(dir string, ip, lan string) (relay.Identity, error) {
	file := filepath.Join(dir, "remote-key.json")
	var id relay.Identity
	b, _ := os.ReadFile(file)
	if json.Unmarshal(b, &id) == nil {
		cert, err := x509.ParseCertificate(id.DER)
		if err == nil && cert.Issuer.String() != "" && cert.VerifyHostname(ip) == nil && cert.VerifyHostname(lan) == nil && time.Until(cert.NotAfter) > 24*time.Hour {
			return id, nil
		}
	}
	id, err := relay.NewIdentity(net.ParseIP(ip), net.ParseIP(lan))
	if err != nil {
		return id, err
	}
	return id, putPrivate(file, id)
}
func (a *access) runRemote(ctx context.Context, dir, lan string, cfg remoteConfig) {
	id, err := remoteIdentity(dir, cfg.Link.IP, lan)
	if err != nil {
		return
	}
	secure, err := id.TLS()
	if err != nil {
		return
	}
	meter := &remoteMeter{dir: dir, limit: cfg.Limit * 1000000000}
	b, _ := os.ReadFile(filepath.Join(dir, "remote-status.json"))
	json.Unmarshal(b, &meter.state)
	meter.month()
	meter.state.Local = false
	meter.state.Online = false
	// 播放优先：搬移在下一块开始前检查活跃流与最近读取窗口。
	if a.move != nil {
		// 换绑时先等助手作废旧设备。助手通信失败时关闭其通道，播放仍可启动。
		if a.move.bridge != nil {
			_ = a.move.bindRelay(cfg.Link.Certificate, id.DER)
		}
		a.move.SetBusyProbe(func() bool {
			meter.Lock()
			defer meter.Unlock()
			if meter.stream != nil {
				return true
			}
			now := time.Now().Unix()
			for _, b := range meter.requests {
				if age := now - b.second; age >= 0 && age < 5 && b.requests > 0 {
					return true
				}
			}
			return false
		})
		defer a.move.SetBusyProbe(nil)
	}
	localAddr := net.JoinHostPort(lan, "7099")
	local, err := net.Listen("tcp4", localAddr)
	if err == nil {
		srv := remoteServer(a.playbackOnly(localAddr, nil))
		go srv.Serve(tls.NewListener(local, secure))
		defer srv.Close()
		meter.state.Local = true
	}
	var ready atomic.Int32
	var workers sync.WaitGroup
	if cfg.Enabled {
		address := cfg.Link.Address()
		l := &reverseListener{ctx, make(chan net.Conn)}
		srv := remoteServer(a.playbackOnly(address, meter))
		go srv.Serve(tls.NewListener(l, secure))
		defer srv.Close()
		a.route.Store(&remoteInfo{lan: lan, IP: cfg.Link.IP, Certificate: id.DER, Port: cfg.Link.RelayPort(), meter: meter})
		defer a.route.Store(nil)
		for index := range 4 {
			workers.Add(1)
			go func() {
				defer workers.Done()
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Duration(index) * time.Second):
				}
				for ctx.Err() == nil {
					waiting := false
					c, err := cfg.Link.Acquire(ctx, address, func() { waiting = true; ready.Add(1) })
					if waiting {
						ready.Add(-1)
					}
					if err != nil {
						if waiting {
							continue
						}
						select {
						case <-ctx.Done():
							return
						case <-time.After(3 * time.Second):
						}
						continue
					}
					select {
					case l.conns <- c:
					case <-ctx.Done():
						c.Close()
						return
					}
				}
			}()
		}
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		meter.Lock()
		online := ready.Load() > 0
		meter.month()
		if meter.state.Online != online || time.Now().Unix()-meter.state.Updated >= 20 || ctx.Err() != nil {
			meter.state.Online = online && ctx.Err() == nil
			if ctx.Err() != nil {
				meter.state.Local = false
			}
			meter.persist()
		}
		meter.Unlock()
		if ctx.Err() != nil {
			workers.Wait()
			return
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

func (a *access) watchRemote(ctx context.Context, dir, lan string) {
	var previous []byte
	var stop func()
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		b, _ := os.ReadFile(filepath.Join(dir, "remote.json"))
		if !bytes.Equal(b, previous) {
			if stop != nil {
				stop()
				stop = nil
			}
			previous = b
			var cfg remoteConfig
			if json.Unmarshal(b, &cfg) == nil && cfg.valid() {
				child, cancel := context.WithCancel(ctx)
				done := make(chan struct{})
				go func() { defer close(done); a.runRemote(child, dir, lan, cfg) }()
				stop = func() { cancel(); <-done }
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
