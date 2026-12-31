package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const adminCookie = "liteplay_admin"
const adminTTL = 24 * time.Hour

// 本机播放器保持免配对，管理接口仍需独立登录。
func (a *access) localHTTP(w http.ResponseWriter, r *http.Request) {
	if !a.serveAdmin(w, r) {
		a.servePlayback(w, r, 0, nil)
	}
}

func (a *access) serveAdmin(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != "/admin" && !strings.HasPrefix(r.URL.Path, "/admin/") {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if !servePage(w, r) {
		a.adminAPI(w, r)
	}
	return true
}

func setAdminCookie(w http.ResponseWriter, secret string) {
	age := int(adminTTL.Seconds())
	if secret == "" {
		age = -1
	}
	http.SetCookie(w, &http.Cookie{Name: adminCookie, Value: secret, Path: "/admin", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: age})
}

// 只保留一个有效会话，重新登录、退出或进程重启即失效。
func (a *access) login(w http.ResponseWriter, code string) {
	a.mu.Lock()
	status := a.adminCode.consume(a.now(), code)
	var token string
	if status == http.StatusOK {
		var buf [32]byte
		rand.Read(buf[:])
		token = base64.RawURLEncoding.EncodeToString(buf[:])
		a.session = sha256.Sum256([]byte(token))
		a.until = a.now().Add(adminTTL)
	}
	a.mu.Unlock()
	if status != http.StatusOK {
		fail(w, status)
		return
	}
	setAdminCookie(w, token)
	w.WriteHeader(http.StatusNoContent)
}

func (a *access) checkAdmin(r *http.Request, logout bool) bool {
	c, err := r.Cookie(adminCookie)
	if err != nil || len(c.Value) != 43 {
		return false
	}
	digest := sha256.Sum256([]byte(c.Value))
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.now().Before(a.until) || subtle.ConstantTimeCompare(digest[:], a.session[:]) != 1 {
		return false
	}
	if logout {
		a.until = time.Time{}
		a.session = [32]byte{}
	}
	return true
}

func (a *access) adminAPI(w http.ResponseWriter, r *http.Request) {
	op := strings.TrimPrefix(r.URL.Path, "/admin/api/")
	var req struct {
		Encode      *encodeRequest `json:"encode"`
		Trash       *trashRequest  `json:"trash"`
		Code        string         `json:"code"`
		ID          int64          `json:"id"`
		Name        string         `json:"name"`
		Generation  uint64         `json:"generation"`
		Directory   string         `json:"directory"`
		Directories []string       `json:"directories"`
	}
	if r.URL.RawQuery != "" || r.Header.Get("X-LitePlay") != "1" {
		fail(w, 403)
		return
	}
	if r.Method == "POST" {
		if !browserWrite(r) {
			fail(w, 403)
			return
		}
		// 搬移管理操作使用独立请求结构，沿用同一会话与防跨站检查。
		if strings.HasPrefix(op, "move-") {
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
			dec.DisallowUnknownFields()
			var mq adminMoveRequest
			if dec.Decode(&mq) != nil || dec.Decode(new(any)) != io.EOF {
				fail(w, 400)
				return
			}
			if !a.checkAdmin(r, false) {
				fail(w, 401)
				return
			}
			a.moveAdmin(w, r, op, mq)
			return
		}
		limit := int64(8192)
		if op == "sources" {
			limit = 1 << 20
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
		dec.DisallowUnknownFields()
		if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
			fail(w, 400)
			return
		}
		if op == "login" {
			a.login(w, req.Code)
			return
		}
	}
	if !a.checkAdmin(r, r.Method == "POST" && op == "logout") {
		fail(w, 401)
		return
	}
	if a.s.selected.Load().whole && (op == "browse" || op == "select" || op == "sources") {
		fail(w, 403)
		return
	}
	switch r.Method + " " + op {
	case "GET recycle", "POST recycle":
		a.recycleAdmin(w, r, req.Trash)
	case "GET transcode", "POST transcode":
		a.s.versions.admin(w, r, req.Encode)
	case "GET move-status":
		a.moveAdmin(w, r, op, adminMoveRequest{})
	case "POST approve-player":
		a.approvePlayer(w, req.Name, req.Code)
	case "POST relay-test":
		reply(w, 200, a.measureRelay(r.Context()))
	case "GET library":
		reply(w, 200, a.s.catalogStatus())
	case "POST browse":
		a.s.browse(w, req.Directory)
	case "POST select":
		a.s.selectFolder(w, r.Context(), req.Directory)
	case "POST sources":
		a.s.selectSources(w, r.Context(), req.Directories)
	case "POST scan":
		a.s.beginScan(w)
	case "POST stop-scan":
		a.s.scan.stop()
		reply(w, 200, a.s.catalogStatus())
	case "GET live":
		a.live(w, r)
	case "POST smart":
		a.smart(w, r)
	case "POST logout":
		setAdminCookie(w, "")
		w.WriteHeader(204)
	case "GET overview":
		devices, err := a.devices()
		if err != nil {
			fail(w, 500)
			return
		}
		_, ffmpegErr := exec.LookPath("ffmpeg")
		_, ffprobeErr := exec.LookPath("ffprobe")
		reply(w, 200, map[string]any{
			"devices": devices, "lan": a.host, "platform": runtime.GOOS, "arch": runtime.GOARCH,
			"uptime": int64(a.now().Sub(a.started) / time.Second), "volume_check": a.s.volume.expected != "",
			"ffmpeg": ffmpegErr == nil, "ffprobe": ffprobeErr == nil,
		})
	case "GET storage":
		// 独立于设备列表，配对、刷新授权或查询状态不会唤醒媒体盘。
		root, err := a.s.root()
		if err != nil {
			reply(w, 200, map[string]bool{"available": false})
			return
		}
		total, free := diskSpace(root)
		shared, missing := a.s.sharedAvailable(root)
		root.Close()
		reply(w, 200, map[string]any{"available": true, "shared": shared, "missing": missing, "total": total, "free": free})
	case "POST pair":
		if a.host == "" {
			fail(w, 409)
			return
		}
		a.mu.Lock()
		code, err := a.issueLocked()
		generation := a.pairCode.generation
		a.mu.Unlock()
		if err != nil {
			fail(w, 500)
			return
		}
		reply(w, 200, map[string]any{"code": code, "generation": generation, "ttl": int(codeTTL.Seconds())})
	case "GET pair":
		a.mu.Lock()
		c, paired := a.pairCode, a.paired
		a.mu.Unlock()
		reply(w, 200, map[string]any{"generation": c.generation, "active": c.code != "" && c.remaining > 0 && a.now().Before(c.expires), "paired": paired})
	case "POST cancel":
		a.mu.Lock()
		if req.Generation == a.pairCode.generation {
			a.pairCode.code = ""
		}
		a.mu.Unlock()
		w.WriteHeader(204)
	case "POST rename":
		name := strings.TrimSpace(req.Name)
		if !validName(name) || req.ID <= 0 {
			fail(w, 400)
			return
		}
		res, err := a.s.db.ExecContext(r.Context(), "UPDATE devices SET name=? WHERE id=? AND library=? AND revoked_at IS NULL", name, req.ID, a.s.library)
		if err != nil {
			fail(w, 500)
			return
		}
		n, err := res.RowsAffected()
		if err != nil {
			fail(w, 500)
			return
		}
		if n != 1 {
			fail(w, 404)
			return
		}
		w.WriteHeader(204)
	case "POST revoke":
		if !a.revoke(req.ID) {
			fail(w, 404)
			return
		}
		w.WriteHeader(204)
	default:
		fail(w, 404)
	}
}
