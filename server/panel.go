package main

import (
	"bufio"
	"bytes"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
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
	"time"
)

// 独立的 HTTPS 管理进程。系统操作只经过启动时继承的私有套接字。
const panelCookie = "__Host-liteplay"
const maxUpdate = 48 << 20

type panel struct {
	network                       netip.Prefix
	playerAddr                    string
	issueCode                     func([]string, io.Writer) error
	uploading                     sync.Mutex
	host, localName, passwordFile string
	mu                            sync.Mutex
	token                         [32]byte
	until, retry                  time.Time
	failures                      int
	initial                       bool
	control                       func([]byte, []byte) ([]byte, error)
}

func runPanel(ip string) error {
	if _, err := lanAddress(ip); err != nil {
		return err
	}
	fd, err := strconv.Atoi(os.Getenv("LITEPLAY_FD"))
	if err != nil || fd < 3 {
		return errors.New("缺少管理通道")
	}
	file := os.NewFile(uintptr(fd), "control")
	if file == nil {
		return errors.New("缺少管理通道")
	}
	conn, err := net.FileConn(file)
	file.Close()
	if err != nil {
		return errors.New("无法打开管理通道")
	}
	defer conn.Close()
	name, _ := os.Hostname()
	network, err := netip.ParsePrefix(os.Getenv("LITEPLAY_NETWORK"))
	if err != nil || !network.Contains(netip.MustParseAddr(ip)) {
		return errors.New("家庭网段无效")
	}
	p := &panel{playerAddr: address, issueCode: runControl, host: net.JoinHostPort(ip, "8443"), localName: strings.ToLower(strings.Split(name, ".")[0]) + ".local:8443", passwordFile: "admin.json"}
	var lock sync.Mutex
	p.network = network
	in := bufio.NewReaderSize(conn, 256<<10)
	p.control = func(header, body []byte) ([]byte, error) {
		if !lock.TryLock() {
			return nil, errors.New("操作正在执行")
		}
		defer lock.Unlock()
		conn.SetDeadline(time.Now().Add(100 * time.Second))
		if _, err := conn.Write(append(header, '\n')); err != nil {
			return nil, err
		}
		if len(body) > 0 {
			if _, err := conn.Write(body); err != nil {
				return nil, err
			}
		}
		b, err := in.ReadSlice('\n')
		if err != nil || !json.Valid(b) {
			conn.Close()
			return nil, errors.New("管理通道中断")
		}
		return bytes.Clone(b), nil
	}
	srv := &http.Server{Addr: p.host, Handler: p, ReadHeaderTimeout: 6 * time.Second, ReadTimeout: 150 * time.Second, WriteTimeout: 260 * time.Second, IdleTimeout: 45 * time.Second, MaxHeaderBytes: 16384, ErrorLog: log.New(io.Discard, "", 0), TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12}}
	return srv.ListenAndServeTLS("../cert.pem", "../key.pem")
}

type panelPassword struct {
	Salt, Hash string
	Initial    bool
}

func (p *panel) authorize(w http.ResponseWriter, r *http.Request, op, pass, next string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if op == "password" && !p.validLocked(r) {
		fail(w, 401)
		return
	}
	if time.Now().Before(p.retry) {
		fail(w, 429)
		return
	}
	if pass == "" || len(pass) > 256 {
		fail(w, 400)
		return
	}
	data, err := os.ReadFile(p.passwordFile)
	var stored panelPassword
	if err != nil || json.Unmarshal(data, &stored) != nil {
		fail(w, 503)
		return
	}
	salt, err := hex.DecodeString(stored.Salt)
	if err != nil || len(salt) != 16 {
		fail(w, 503)
		return
	}
	key, err := pbkdf2.Key(sha256.New, pass, salt, 600000, 32)
	if err != nil || subtle.ConstantTimeCompare([]byte(hex.EncodeToString(key)), []byte(stored.Hash)) != 1 {
		p.failures++
		if p.failures >= 5 {
			p.retry = time.Now().Add(time.Minute)
			p.failures = 0
		}
		fail(w, 401)
		return
	}
	p.failures = 0
	if op == "password" {
		if len([]rune(next)) < 12 || len(next) > 256 || next == pass || strings.TrimSpace(next) == "" {
			fail(w, 400)
			return
		}
		rand.Read(salt)
		derived, err := pbkdf2.Key(sha256.New, next, salt, 600000, 32)
		if err != nil {
			fail(w, 500)
			return
		}
		data, _ = json.Marshal(panelPassword{hex.EncodeToString(salt), hex.EncodeToString(derived), false})
		f, err := os.CreateTemp(filepath.Dir(p.passwordFile), ".admin-*")
		if err != nil {
			fail(w, 500)
			return
		}
		defer os.Remove(f.Name())
		_, err = f.Write(data)
		if f.Close() != nil || err != nil || os.Rename(f.Name(), p.passwordFile) != nil {
			fail(w, 500)
			return
		}
		stored.Initial = false
	}
	p.initial = stored.Initial
	var raw [32]byte
	rand.Read(raw[:])
	value := hex.EncodeToString(raw[:])
	p.token = sha256.Sum256([]byte(value))
	p.until = time.Now().Add(adminTTL)
	http.SetCookie(w, &http.Cookie{Name: panelCookie, Value: value, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, Path: "/", MaxAge: int(adminTTL.Seconds())})
	reply(w, 200, map[string]bool{"initial": p.initial})
}

func (p *panel) validLocked(r *http.Request) bool {
	c, err := r.Cookie(panelCookie)
	if err != nil || len(c.Value) != 64 || !time.Now().Before(p.until) {
		return false
	}
	digest := sha256.Sum256([]byte(c.Value))
	return subtle.ConstantTimeCompare(digest[:], p.token[:]) == 1
}

func (p *panel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	host := strings.ToLower(r.Host)
	client, _, _ := net.SplitHostPort(r.RemoteAddr)
	ip, _ := netip.ParseAddr(client)
	if p.network.IsValid() && !p.network.Contains(ip) {
		fail(w, 403)
		return
	}
	origin := r.Header.Get("Origin")
	if r.TLS == nil || (host != p.host && host != p.localName) || !(ip.IsPrivate() || ip.IsLoopback()) || r.URL.RawQuery != "" || (origin != "" && origin != "https://"+host) {
		fail(w, 403)
		return
	}
	path := r.URL.Path
	if r.Method == "GET" {
		switch path {
		case "/admin", "/admin/":
			http.Redirect(w, r, "/", 303)
			return
		case "/":
			h.Set("Content-Type", "text/html; charset=utf-8")
			w.Write(hostedHTML)
			return
		case "/panel.css", "/panel.js":
			data, err := pages.ReadFile("web/host" + path)
			if err != nil {
				fail(w, 404)
				return
			}
			h.Set("Content-Type", map[string]string{".html": "text/html", ".css": "text/css", ".js": "text/javascript"}[filepath.Ext(path)]+"; charset=utf-8")
			w.Write(data)
			return
		case "/icon.svg", "/admin/server.svg", "/admin/admin.css", "/admin/admin.js", "/admin/monitor.js":
			servePage(w, r)
			return
		}
	}
	post := r.Method == "POST"
	if post && (origin == "" || r.Header.Get("X-LitePlay") != "1") {
		fail(w, 403)
		return
	}
	if post && (path == "/host/login" || path == "/host/password") {
		var q struct{ Password, Next string }
		if !panelDecode(w, r, &q) {
			fail(w, 400)
			return
		}
		p.authorize(w, r, strings.TrimPrefix(path, "/host/"), q.Password, q.Next)
		return
	}
	p.mu.Lock()
	ok, initial := p.validLocked(r), p.initial
	if ok && post && (path == "/host/logout" || path == "/admin/api/logout") {
		p.until = time.Time{}
	}
	p.mu.Unlock()
	if !ok {
		fail(w, 401)
		return
	}
	if post && (path == "/host/logout" || path == "/admin/api/logout") {
		http.SetCookie(w, &http.Cookie{Name: panelCookie, Secure: true, HttpOnly: true, Path: "/", MaxAge: -1})
		w.WriteHeader(204)
		return
	}
	if path == "/host/session" && r.Method == "GET" {
		reply(w, 200, map[string]bool{"initial": initial})
		return
	}
	if initial {
		fail(w, 403)
		return
	}
	if strings.HasPrefix(path, "/admin/") {
		if !strings.HasPrefix(path, "/admin/api/") || r.Header.Get("X-LitePlay") != "1" || path == "/admin/api/login" {
			fail(w, 403)
			return
		}
		p.media(w, r, false)
		return
	}
	if !post || !strings.HasPrefix(path, "/host/") {
		fail(w, 404)
		return
	}
	op := strings.TrimPrefix(path, "/host/")
	if op == "relay" || op == "relay-status" {
		p.remoteSettings(w, r, op == "relay")
		return
	}
	if op == "media" {
		p.media(w, r, true)
		return
	}
	var q struct{ UUID, Mode, Secret string }
	var payload []byte
	switch op {
	case "update":
		if !p.uploading.TryLock() {
			fail(w, 429)
			return
		}
		defer p.uploading.Unlock()
		if r.ContentLength < 65 || r.ContentLength > maxUpdate {
			fail(w, 413)
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxUpdate))
		if err != nil || int64(len(data)) != r.ContentLength {
			fail(w, 400)
			return
		}
		payload = data
	case "status", "mount", "unmount", "share", "smbpassword", "scanmode", "restart", "rollback", "ffmpeg-install", "ffmpeg-status":
		if !panelDecode(w, r, &q) || len(q.Secret) > 200 || len(q.UUID) > 40 || len(q.Mode) > 16 {
			fail(w, 400)
			return
		}
	default:
		fail(w, 404)
		return
	}
	header, _ := json.Marshal(map[string]any{"op": op, "uuid": q.UUID, "mode": q.Mode, "secret": q.Secret, "size": len(payload)})
	response, err := p.control(header, payload)
	if err != nil {
		fail(w, 503)
		return
	}
	h.Set("Content-Type", "application/json; charset=utf-8")
	w.Write(response)
}
func panelDecode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	return dec.Decode(v) == nil && dec.Decode(new(any)) == io.EOF
}

// 只转发管理 API。播放器的本机免配对路径绝不能成为网页代理目标。
var mediaOp = regexp.MustCompile("^/admin/api/[a-z-]+$")
var adminNumber = regexp.MustCompile("[0-9]{8}")

func (p *panel) media(w http.ResponseWriter, r *http.Request, login bool) {
	path := r.URL.Path
	var body io.Reader
	if login {
		var message strings.Builder
		if p.issueCode([]string{"admin"}, &message) != nil {
			fail(w, 503)
			return
		}
		code := adminNumber.FindString(message.String())
		if code == "" {
			fail(w, 503)
			return
		}
		data, _ := json.Marshal(map[string]string{"code": code})
		body = bytes.NewReader(data)
		path = "/admin/api/login"
	} else {
		if !mediaOp.MatchString(path) || (r.Method != "GET" && r.Method != "POST") {
			fail(w, 403)
			return
		}
		if r.Method == "POST" {
			body = http.MaxBytesReader(w, r.Body, 1<<20)
		}
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, "http://"+p.playerAddr+path, body)
	if err != nil {
		fail(w, 400)
		return
	}
	req.Header.Set("X-LitePlay", "1")
	req.Header.Set("Origin", "http://"+p.playerAddr)
	req.Header.Set("Content-Type", "application/json")
	if c, e := r.Cookie(adminCookie); !login && e == nil {
		req.AddCookie(c)
	}
	client := http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		fail(w, 503)
		return
	}
	defer resp.Body.Close()
	if login {
		for _, c := range resp.Cookies() {
			if c.Name == adminCookie && len(c.Value) == 43 {
				c.Secure = true
				c.HttpOnly = true
				c.Domain = ""
				c.Path = "/admin"
				http.SetCookie(w, c)
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, io.LimitReader(resp.Body, 4<<20))
}
