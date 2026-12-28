package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"liteplay/server/internal/moveproto"
	"liteplay/server/internal/movesink"
)

// moveSettings 是管理员在家庭管理页配置的搬移策略。默认关闭。
// 额度与播放额度分开；未配置额度时不启用公网搬移。
type moveSettings struct {
	Enabled          bool   `json:"enabled"`
	Scope            string `json:"scope"`
	MaxMbps          int    `json:"maxMbps"`
	QuotaGB          int64  `json:"quotaGB"`
	PlaybackPriority bool   `json:"playbackPriority"`
	ConfigVersion    int64  `json:"configVersion"`
}

func (m moveSettings) valid() bool {
	if m.MaxMbps != 0 && m.MaxMbps != 2 && m.MaxMbps != 5 && m.MaxMbps != 10 && m.MaxMbps != 20 {
		return false
	}
	if m.QuotaGB < 0 || m.QuotaGB > 100000 {
		return false
	}
	return true
}

// moveService 持有接收助手与策略。网络层先验证令牌、作用域与长度，
// 助手再独立复核卷、目录、归属与代次。搬移不进入播放计数与流锁。
type moveService struct {
	mu       sync.Mutex
	sink     *movesink.Sink
	settings moveSettings
	dir      string // 数据目录（move.json 与 move.sqlite）
	relayDir string // remote.json / remote-key.json 所在目录
}

func newMoveService(root, dataDir, volumeID, alias, relayDir string) (*moveService, error) {
	sink, err := movesink.Open(movesink.Config{
		Root: root, DataDir: dataDir, VolumeID: volumeID, VolumeAlias: alias,
		Scope: ".", Writable: true,
	})
	if err != nil {
		return nil, err
	}
	m := &moveService{sink: sink, dir: dataDir, relayDir: relayDir,
		settings: moveSettings{MaxMbps: 5, PlaybackPriority: true}}
	raw, _ := os.ReadFile(filepath.Join(dataDir, "move.json"))
	if json.Unmarshal(raw, &m.settings) == nil && m.settings.valid() {
		if m.settings.Scope != "" && m.settings.Scope != "." {
			if err := sink.UpdateScope(m.settings.Scope); err != nil {
				sink.Close()
				return nil, err
			}
		}
	} else {
		m.settings = moveSettings{MaxMbps: 5, PlaybackPriority: true}
	}
	return m, nil
}

func (m *moveService) close() { m.sink.Close() }

func (m *moveService) saveSettings() error {
	return putPrivate(filepath.Join(m.dir, "move.json"), m.settings)
}

// moveAuth 从专用 Authorization 头反查搬移设备。播放令牌、管理 Cookie
// 与扫码会话都不能通过；这里只认 move_devices 表中的摘要。
func (m *moveService) authenticate(r *http.Request) (movesink.Device, int, moveproto.Code) {
	auth := r.Header.Values("Authorization")
	if len(auth) != 1 {
		return movesink.Device{}, 401, moveproto.Denied
	}
	scheme, token, ok := strings.Cut(auth[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || len(token) != 43 {
		return movesink.Device{}, 401, moveproto.Denied
	}
	digest := sha256.Sum256([]byte(token))
	device, err := m.sink.Authenticate(digest[:])
	switch {
	case err == nil:
		return device, 0, moveproto.OK
	case errors.Is(err, movesink.Revoked):
		return device, 401, moveproto.Revoked
	case errors.Is(err, movesink.Expired):
		return device, 401, moveproto.AuthExpired
	default:
		return device, 401, moveproto.Denied
	}
}

func moveFail(w http.ResponseWriter, requestID string, status int, code moveproto.Code, retry int64) {
	reply(w, status, moveproto.Fail(requestID, code, retry))
}

// serveMove 是 /move/v1 的精确分发。只接受固定路径与方法，
// 拒绝查询串、Cookie、Origin、跨站与多余头。其余路径仍走播放白名单。
func (a *access) serveMove(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if a.move == nil {
		fail(w, 404)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, moveproto.Root)
	if r.URL.RawQuery != "" || r.URL.RawPath != "" || r.Header.Get("Origin") != "" || r.Header.Get("Cookie") != "" ||
		len(r.Header.Values("Authorization")) > 1 {
		fail(w, 403)
		return
	}
	m := a.move
	m.mu.Lock()
	enabled := m.settings.Enabled
	m.mu.Unlock()
	if !enabled {
		moveFail(w, "", 403, moveproto.Denied, 0)
		return
	}
	switch {
	case path == "/enroll" && r.Method == "POST":
		m.enroll(w, r)
	case path == "/capabilities" && r.Method == "POST":
		m.control(w, r, m.capabilities)
	case path == "/dirs" && r.Method == "POST":
		m.control(w, r, m.dirs)
	default:
		fail(w, 404)
	}
}

// control 解码通用控制体并完成设备鉴权，再交给具体操作。
func (m *moveService) control(w http.ResponseWriter, r *http.Request, op func(http.ResponseWriter, *http.Request, movesink.Device, moveControl)) {
	device, status, code := m.authenticate(r)
	if status != 0 {
		moveFail(w, "", status, code, 0)
		return
	}
	var c moveControl
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, moveproto.MaxControlBytes))
	if err != nil || moveproto.DecodeStrict(raw, &c) != nil || c.Protocol != moveproto.Version || c.RequestID == "" {
		moveFail(w, c.RequestID, 400, moveproto.Invalid, 0)
		return
	}
	op(w, r, device, c)
}

// moveControl 是控制请求的公共字段。业务字段按操作附加。
type moveControl struct {
	Protocol  int    `json:"protocol"`
	RequestID string `json:"requestId"`
	DirID     string `json:"dirId,omitempty"`
	Cursor    string `json:"cursor,omitempty"`
	PageSize  int    `json:"pageSize,omitempty"`
}

func (m *moveService) capabilities(w http.ResponseWriter, r *http.Request, device movesink.Device, c moveControl) {
	caps, err := m.sink.Capabilities(device.ID)
	if err != nil {
		moveFail(w, c.RequestID, 503, moveproto.Offline, 2000)
		return
	}
	reply(w, 200, map[string]any{"requestId": c.RequestID, "code": moveproto.OK, "capabilities": caps})
}

func (m *moveService) dirs(w http.ResponseWriter, r *http.Request, device movesink.Device, c moveControl) {
	page, err := m.sink.ListDirs(device.ID, c.DirID, c.Cursor, c.PageSize)
	switch {
	case err == nil:
		reply(w, 200, map[string]any{"requestId": c.RequestID, "code": moveproto.OK, "page": page})
	case errors.Is(err, movesink.ErrOffline):
		moveFail(w, c.RequestID, 503, moveproto.Offline, 5000)
	case errors.Is(err, movesink.ErrVolumeChanged):
		moveFail(w, c.RequestID, 409, moveproto.VolumeChanged, 0)
	case errors.Is(err, movesink.ErrDirChanged):
		moveFail(w, c.RequestID, 409, moveproto.DirChanged, 0)
	case errors.Is(err, movesink.Revoked):
		moveFail(w, c.RequestID, 401, moveproto.Revoked, 0)
	default:
		moveFail(w, c.RequestID, 403, moveproto.Denied, 0)
	}
}

// enrollRequest 是兑换请求。一次性秘密与长期凭据摘要都在体中，
// 不进 URL、日志或错误文本。
type enrollRequest struct {
	Protocol         int    `json:"protocol"`
	RequestID        string `json:"requestId"`
	Enrollment       string `json:"enrollment"`
	Secret           string `json:"secret"`
	DeviceID         string `json:"deviceId"`
	Alias            string `json:"alias"`
	CredentialDigest string `json:"credentialDigest"`
	ClientVersion    string `json:"clientVersion"`
}

func (m *moveService) enroll(w http.ResponseWriter, r *http.Request) {
	var q enrollRequest
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, moveproto.MaxControlBytes))
	if err != nil || moveproto.DecodeStrict(raw, &q) != nil || q.Protocol != moveproto.Version || q.RequestID == "" {
		moveFail(w, q.RequestID, 400, moveproto.Invalid, 0)
		return
	}
	secret, err := base64.StdEncoding.DecodeString(q.Secret)
	if err != nil || len(secret) != 32 {
		moveFail(w, q.RequestID, 400, moveproto.Invalid, 0)
		return
	}
	digest, err := base64.StdEncoding.DecodeString(q.CredentialDigest)
	if err != nil || len(digest) != 32 {
		moveFail(w, q.RequestID, 400, moveproto.Invalid, 0)
		return
	}
	device, err := m.sink.Enroll(q.Enrollment, secret, q.DeviceID, q.Alias, digest)
	switch {
	case err == nil:
		reply(w, 200, map[string]any{"requestId": q.RequestID, "code": moveproto.OK,
			"device": device, "instance": m.sink.Instance()})
	case errors.Is(err, movesink.Expired):
		moveFail(w, q.RequestID, 401, moveproto.AuthExpired, 0)
	case errors.Is(err, movesink.Conflict):
		moveFail(w, q.RequestID, 409, moveproto.Denied, 0)
	default:
		moveFail(w, q.RequestID, 401, moveproto.Denied, 0)
	}
}

// moveAdmin 处理管理中心的搬移操作（经现有管理会话与防跨站检查）。
func (a *access) moveAdmin(w http.ResponseWriter, r *http.Request, op string, req adminMoveRequest) {
	w.Header().Set("Cache-Control", "no-store")
	if a.move == nil {
		fail(w, 404)
		return
	}
	m := a.move
	switch op {
	case "move-status":
		m.mu.Lock()
		settings := m.settings
		m.mu.Unlock()
		devices, _ := m.sink.Devices()
		enrollments, _ := m.sink.Enrollments()
		overview := m.sink.Overview()
		reply(w, 200, map[string]any{
			"enabled": settings.Enabled, "settings": settings,
			"instance": m.sink.Instance(), "volumeId": m.sink.VolumeID(),
			"epoch": m.sink.Epoch(), "scopeId": m.sink.ScopeID(),
			"writable": m.sink.Writable(), "freeBytes": overview.FreeBytes,
			"devices": devices, "enrollments": enrollments,
			"relayBound": m.relayBinding() != nil,
		})
	case "move-settings":
		m.mu.Lock()
		defer m.mu.Unlock()
		if req.ConfigVersion != m.settings.ConfigVersion {
			fail(w, 409)
			return
		}
		next := m.settings
		if req.Enabled != nil {
			next.Enabled = *req.Enabled
		}
		if req.MaxMbps != 0 {
			next.MaxMbps = req.MaxMbps
		}
		if req.QuotaGB != nil {
			next.QuotaGB = *req.QuotaGB
		}
		if req.PlaybackPriority != nil {
			next.PlaybackPriority = *req.PlaybackPriority
		}
		if !next.valid() {
			fail(w, 400)
			return
		}
		if req.Scope != "" && req.Scope != m.settings.Scope {
			if err := m.sink.UpdateScope(req.Scope); err != nil {
				fail(w, 400)
				return
			}
			next.Scope = req.Scope
		}
		next.ConfigVersion++
		if m.saveSettings() != nil {
			fail(w, 500)
			return
		}
		m.settings = next
		reply(w, 200, map[string]any{"settings": next})
	case "move-enroll":
		binding := m.relayBinding()
		if binding == nil {
			fail(w, 409)
			return
		}
		alias := strings.TrimSpace(req.Alias)
		if alias == "" || len([]rune(alias)) > 32 {
			fail(w, 400)
			return
		}
		e, secret, err := m.sink.CreateEnrollment(alias, req.Scope, 10*time.Minute)
		if err != nil {
			fail(w, 400)
			return
		}
		binding.Enrollment = e.ID
		binding.Secret = base64.StdEncoding.EncodeToString(secret)
		binding.Expires = e.Expires
		binding.Alias = alias
		data, _ := json.Marshal(binding)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="liteplay-binding.lpmove"`)
		w.Write(data)
	case "move-revoke":
		if req.Device != "" {
			if err := m.sink.RevokeDevice(req.Device); err != nil {
				fail(w, 404)
				return
			}
		} else if req.Enrollment != "" {
			if err := m.sink.RevokeEnrollment(req.Enrollment); err != nil {
				fail(w, 404)
				return
			}
		} else {
			fail(w, 400)
			return
		}
		w.WriteHeader(204)
	default:
		fail(w, 404)
	}
}

// relayBinding 读取当前中转绑定与家庭端点证书，构造绑定文件骨架。
// 只含公开材料；一次性秘密在签发时填入。
func (m *moveService) relayBinding() *moveproto.Binding {
	if m.relayDir == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(m.relayDir, "remote.json"))
	if err != nil {
		return nil
	}
	var cfg remoteConfig
	if json.Unmarshal(raw, &cfg) != nil || !cfg.valid() {
		return nil
	}
	idRaw, err := os.ReadFile(filepath.Join(m.relayDir, "remote-key.json"))
	if err != nil {
		return nil
	}
	var id struct{ DER []byte }
	if json.Unmarshal(idRaw, &id) != nil || len(id.DER) == 0 {
		return nil
	}
	return &moveproto.Binding{
		Protocol: moveproto.Version, Instance: m.sink.Instance(),
		RelayHost: cfg.Link.IP, RelayPort: 7099,
		Certificate: base64.StdEncoding.EncodeToString(id.DER),
		Fingerprint: moveproto.Fingerprint(id.DER),
	}
}

// adminMoveRequest 是管理面搬移操作的请求字段。
type adminMoveRequest struct {
	Alias            string `json:"alias"`
	Scope            string `json:"scope"`
	Device           string `json:"device"`
	Enrollment       string `json:"enrollment"`
	Enabled          *bool  `json:"enabled"`
	MaxMbps          int    `json:"maxMbps"`
	QuotaGB          *int64 `json:"quotaGB"`
	PlaybackPriority *bool  `json:"playbackPriority"`
	ConfigVersion    int64  `json:"configVersion"`
}
