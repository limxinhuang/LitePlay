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
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const codeTTL = 2 * time.Minute
const guesses = 5

// 只挂载到局域网监听器。授权检查和撤销共享锁，流传输不持锁。
type access struct {
	host      string
	s         *server
	now       func() time.Time
	mu        sync.Mutex
	code      string
	expires   time.Time
	remaining int
	revoked   map[int64]chan struct{}
}

func newAccess(s *server) *access {
	return &access{s: s, now: time.Now, revoked: make(map[int64]chan struct{})}
}

func (a *access) issue() (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	a.code = fmt.Sprintf("%06d", n)
	a.expires = a.now().Add(codeTTL)
	a.remaining = guesses
	return a.code, nil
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
	reply(w, 201, map[string]any{"device_id": id, "token": token})
}

func (a *access) exchange(name, code string) (int64, string, int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.code == "" || !a.now().Before(a.expires) {
		return 0, "", 401
	}
	if a.remaining <= 0 {
		return 0, "", 429
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(a.code)) != 1 {
		a.remaining--
		return 0, "", 401
	}
	a.code = ""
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

func (a *access) authorize(r *http.Request) (<-chan struct{}, error) {
	auth := r.Header.Values("Authorization")
	if len(auth) == 0 {
		if c, err := r.Cookie(browserCookie); err == nil {
			auth = []string{"Bearer " + c.Value}
		}
	}
	if len(auth) != 1 {
		return nil, sql.ErrNoRows
	}
	scheme, token, ok := strings.Cut(auth[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || len(token) != 43 {
		return nil, sql.ErrNoRows
	}
	digest := sha256.Sum256([]byte(token))
	a.mu.Lock()
	defer a.mu.Unlock()
	var id int64
	err := a.s.db.QueryRowContext(r.Context(), `SELECT id FROM devices WHERE library=? AND digest=? AND revoked_at IS NULL`,
		a.s.library, digest[:]).Scan(&id)
	if err != nil {
		return nil, err
	}
	if a.revoked[id] == nil {
		a.revoked[id] = make(chan struct{})
	}
	return a.revoked[id], nil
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
	if servePage(w, r) {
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
	stop, err := a.authorize(r)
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
	a.s.ServeHTTP(guardedWriter{w, stop}, r)
}

func (a *access) list(out io.Writer) error {
	rows, err := a.s.db.Query("SELECT id,name,created_at FROM devices WHERE library=? AND revoked_at IS NULL ORDER BY id", a.s.library)
	if err != nil {
		return err
	}
	defer rows.Close()
	fmt.Fprintln(out, "设备编号  配对时间  名称")
	for rows.Next() {
		var id, ms int64
		var name string
		if err = rows.Scan(&id, &name, &ms); err != nil {
			return err
		}
		fmt.Fprintf(out, "%d  %s  %q\n", id, time.UnixMilli(ms).Format("2006-01-02 15:04"), name)
	}
	return rows.Err()
}

// 仅通过服务端标准输入管理，无网络管理接口。
func (a *access) console(in io.Reader, out io.Writer) {
	scanner := bufio.NewScanner(in)
	for scanner.Scan() {
		args := strings.Fields(scanner.Text())
		switch {
		case len(args) == 1 && args[0] == "pair":
			code, err := a.issue()
			if err != nil {
				fmt.Fprintln(out, "生成失败")
				continue
			}
			fmt.Fprintf(out, "一次性配对码 %s，2 分钟内有效，最多试错 5 次。\n", code)
		case len(args) == 1 && args[0] == "devices":
			if a.list(out) != nil {
				fmt.Fprintln(out, "设备列表读取失败")
			}
		case len(args) == 2 && args[0] == "revoke":
			id, err := strconv.ParseInt(args[1], 10, 64)
			if err == nil && a.revoke(id) {
				fmt.Fprintln(out, "已撤销")
			} else {
				fmt.Fprintln(out, "撤销失败，请核对编号")
			}
		default:
			fmt.Fprintln(out, "命令可用 pair、devices、revoke 编号")
		}
	}
}
