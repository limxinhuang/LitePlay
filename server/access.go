package main

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

const codeTTL = 2 * time.Minute
const guesses = 5

// 两个监听器共用管理状态。播放鉴权只挂载到局域网监听器。
type access struct {
	route        atomic.Pointer[remoteInfo]
	viewPairs    movePairs
	desktopPairs movePairs
	consoleURL   string
	host         string
	s            *server
	move         *moveService
	now          func() time.Time
	started      time.Time
	mu           sync.Mutex
	pairCode     challenge
	paired       bool
	adminCode    challenge
	session      [32]byte
	until        time.Time
	revoked      map[int64]chan struct{}
	seen         map[int64]int64
	traffic      playMeter
	monitor      hostMonitor
	smartBusy    sync.Mutex
}

func newAccess(s *server) *access {
	return &access{s: s, now: time.Now, started: time.Now(), revoked: make(map[int64]chan struct{}), seen: make(map[int64]int64)}
}

// 设备配对和管理登录分别使用独立的一次性码，调用时持有 access.mu。
type challenge struct {
	code       string
	expires    time.Time
	remaining  int
	generation uint64
}

func (c *challenge) issue(now time.Time, digits int) (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(int64(math.Pow10(digits))))
	if err != nil {
		return "", err
	}
	c.code = fmt.Sprintf("%0*d", digits, n)
	c.expires = now.Add(codeTTL)
	c.remaining = guesses
	c.generation++
	return c.code, nil
}

func (c *challenge) consume(now time.Time, code string) int {
	if c.code == "" || !now.Before(c.expires) {
		return 401
	}
	if c.remaining <= 0 {
		return 429
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(c.code)) != 1 {
		c.remaining--
		return 401
	}
	c.code = ""
	return 200
}

func (a *access) issue() (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.issueLocked()
}

func (a *access) issueLocked() (string, error) {
	a.paired = false
	return a.pairCode.issue(a.now(), 6)
}

func validName(name string) bool {
	if name == "" || utf8.RuneCountInString(name) > 32 {
		return false
	}
	for _, r := range name {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

func (a *access) pair(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
		Name string `json:"name"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
		fail(w, 400)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if !validName(req.Name) {
		fail(w, 400)
		return
	}
	id, token, status := a.exchange(req.Name, req.Code)
	if status != 201 {
		fail(w, status)
		return
	}
	if r.URL.Path == "/web/pair" {
		sessionCookie(w, token)
		reply(w, 201, map[string]any{"device_id": id})
		return
	}
	reply(w, 201, map[string]any{"device_id": id, "token": token, "relay": a.route.Load()})
}

func (a *access) exchange(name, code string) (int64, string, int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if status := a.pairCode.consume(a.now(), code); status != 200 {
		return 0, "", status
	}
	id, token, status := a.issueDevice(name)
	a.paired = status == 201
	return id, token, status
}

// Caller must have consumed a local code or approved a live desktop session.
func (a *access) issueDevice(name string) (int64, string, int) {
	var secret [32]byte
	rand.Read(secret[:])
	token := base64.RawURLEncoding.EncodeToString(secret[:])
	digest := sha256.Sum256([]byte(token))
	var id int64
	err := a.s.db.QueryRow(`INSERT INTO devices(library,name,digest,created_at) VALUES(?,?,?,?) RETURNING id`,
		a.s.library, name, digest[:], a.now().UnixMilli()).Scan(&id)
	if err != nil {
		return 0, "", 500
	}
	return id, token, 201
}

func (a *access) authorize(r *http.Request) (int64, <-chan struct{}, error) {
	auth := r.Header.Values("Authorization")
	if len(auth) == 0 {
		if c, err := r.Cookie(browserCookie); err == nil {
			auth = []string{"Bearer " + c.Value}
		}
	}
	if len(auth) != 1 {
		return 0, nil, sql.ErrNoRows
	}
	scheme, token, ok := strings.Cut(auth[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || len(token) != 43 {
		return 0, nil, sql.ErrNoRows
	}
	digest := sha256.Sum256([]byte(token))
	a.mu.Lock()
	defer a.mu.Unlock()
	var id int64
	err := a.s.db.QueryRowContext(r.Context(), `SELECT id FROM devices WHERE library=? AND digest=? AND revoked_at IS NULL`,
		a.s.library, digest[:]).Scan(&id)
	if err != nil {
		return 0, nil, err
	}
	if a.revoked[id] == nil {
		a.revoked[id] = make(chan struct{})
	}
	a.seen[id] = a.now().UnixMilli()
	return id, a.revoked[id], nil
}

func (a *access) revoke(id int64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	res, err := a.s.db.Exec(`UPDATE devices SET revoked_at=? WHERE id=? AND library=? AND revoked_at IS NULL`,
		a.now().UnixMilli(), id, a.s.library)
	if err != nil {
		return false
	}
	count, err := res.RowsAffected()
	if err != nil || count != 1 {
		return false
	}
	if stop := a.revoked[id]; stop != nil {
		close(stop)
		delete(a.revoked, id)
	}
	delete(a.seen, id)
	a.traffic.forget(id)
	return true
}

// 防止已撤销的设备继续下载已打开的长连接。客户端已缓存的数据无法收回。
type guardedWriter struct {
	http.ResponseWriter
	stop <-chan struct{}
}

func (w guardedWriter) Write(p []byte) (int, error) {
	select {
	case <-w.stop:
		return 0, io.ErrClosedPipe
	default:
		return w.ResponseWriter.Write(p)
	}
}

func (a *access) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if (a.host != "" && r.Host != a.host) || !sameSiteRequest(w, r) {
		fail(w, 403)
		return
	}
	if a.consoleURL != "" && (r.URL.Path == "/admin" || strings.HasPrefix(r.URL.Path, "/admin/")) {
		if r.Method == "GET" && (r.URL.Path == "/admin" || r.URL.Path == "/admin/") {
			http.Redirect(w, r, a.consoleURL, http.StatusSeeOther)
		} else {
			fail(w, 403)
		}
		return
	}
	if a.serveAdmin(w, r) || servePage(w, r) {
		return
	}
	if r.Method == "POST" && (r.URL.Path == "/web/pair" || r.URL.Path == "/web/forget") {
		if !browserWrite(r) {
			fail(w, 403)
			return
		}
		if r.URL.Path == "/web/forget" {
			sessionCookie(w, "")
			w.WriteHeader(204)
			return
		}
		a.pair(w, r)
		return
	}
	if r.URL.Path == "/pair" && r.Method == "POST" && r.Header.Get("Origin") == "" {
		a.pair(w, r)
		return
	}
	id, stop, err := a.authorize(r)
	if errors.Is(err, sql.ErrNoRows) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		fail(w, 401)
		return
	}
	if err != nil {
		fail(w, 500)
		return
	}
	if len(r.Header.Values("Authorization")) == 0 && r.Method != "GET" && r.Method != "HEAD" && !browserWrite(r) {
		fail(w, 403)
		return
	}
	if r.Method == "GET" && r.URL.Path == "/remote-info" && r.Header.Get("Authorization") != "" {
		reply(w, 200, map[string]any{"relay": a.route.Load()})
		return
	}
	a.servePlayback(w, r, id, stop)
}

func (a *access) list(out io.Writer) error {
	devices, err := a.devices()
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "设备编号  配对时间  名称")
	for _, d := range devices {
		fmt.Fprintf(out, "%d  %s  %q\n", d.ID, time.UnixMilli(d.Created).Format("2006-01-02 15:04"), d.Name)
	}
	return nil
}

type device struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Created int64  `json:"created_at"`
	Seen    int64  `json:"last_seen"`
}

func (a *access) devices() ([]device, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	rows, err := a.s.db.Query("SELECT id,name,created_at FROM devices WHERE library=? AND revoked_at IS NULL ORDER BY id", a.s.library)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []device{}
	for rows.Next() {
		var d device
		if err = rows.Scan(&d.ID, &d.Name, &d.Created); err != nil {
			return nil, err
		}
		d.Seen = a.seen[d.ID]
		items = append(items, d)
	}
	return items, rows.Err()
}

// 前台终端和 Linux 本机管理命令共用同一套配对及撤销逻辑。
func (a *access) command(args []string, out io.Writer) error {
	switch {
	case len(args) == 1 && args[0] == "admin":
		a.mu.Lock()
		code, err := a.adminCode.issue(a.now(), 8)
		a.mu.Unlock()
		if err != nil {
			return errors.New("生成管理码失败")
		}
		fmt.Fprintf(out, "一次性管理码 %s，2 分钟内有效，仅用于 /admin/ 登录。\n", code)
	case len(args) == 1 && args[0] == "pair":
		code, err := a.issue()
		if err != nil {
			return errors.New("生成失败")
		}
		fmt.Fprintf(out, "一次性配对码 %s，2 分钟内有效，最多试错 5 次。\n", code)
	case len(args) == 1 && args[0] == "devices":
		if a.list(out) != nil {
			return errors.New("设备列表读取失败")
		}
	case len(args) == 2 && args[0] == "revoke":
		id, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil || !a.revoke(id) {
			return errors.New("撤销失败，请核对编号")
		}
		fmt.Fprintln(out, "已撤销")
	default:
		return errors.New("命令可用 admin、pair、devices、revoke 编号")
	}
	return nil
}

func (a *access) console(in io.Reader, out io.Writer) {
	scanner := bufio.NewScanner(in)
	for scanner.Scan() {
		if err := a.command(strings.Fields(scanner.Text()), out); err != nil {
			fmt.Fprintln(out, err)
		}
	}
}
