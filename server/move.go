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
	"strconv"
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
	pairs     movePairs
	bridge    *moveBridge
	public    *moveproto.Binding
	mu        sync.Mutex
	sink      *movesink.Sink
	settings  moveSettings
	dir       string // 数据目录（move.json 与 move.sqlite）
	relayDir  string // remote.json / remote-key.json 所在目录
	busyProbe func() bool
}

func newMoveService(root, dataDir, volumeID, alias, relayDir string) (*moveService, error) {
	m := &moveService{dir: dataDir, relayDir: relayDir, settings: moveSettings{MaxMbps: 5, PlaybackPriority: true}}
	raw, err := os.ReadFile(filepath.Join(dataDir, "move.json"))
	if err == nil {
		if json.Unmarshal(raw, &m.settings) != nil || !m.settings.valid() {
			return nil, errors.New("搬移设置损坏，拒绝启动")
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	sink, err := movesink.Open(movesink.Config{Root: root, DataDir: dataDir, VolumeID: volumeID, VolumeAlias: alias, Scope: m.settings.Scope, Writable: true})
	if err != nil {
		return nil, err
	}
	m.sink = sink
	m.applyPolicy()
	return m, nil
}

func (m *moveService) close() {
	if m.bridge != nil {
		m.bridge.close()
		return
	}
	m.sink.Close()
}

// SetBusyProbe 接入播放优先探针（活跃流与最近读取窗口）。
func (m *moveService) SetBusyProbe(fn func() bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.busyProbe = fn
	m.applyPolicy()
}

func (m *moveService) applyPolicy() {
	if m.sink == nil {
		return
	}
	probe := m.busyProbe
	if !m.settings.PlaybackPriority {
		probe = nil
	}
	m.sink.SetPolicy(m.settings.QuotaGB*1000000000, m.settings.MaxMbps, probe)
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
	if a.move.bridge != nil {
		if a.s != nil && a.s.versions != nil && r.Method == "PUT" && r.URL.Path == moveproto.Root+"/chunk" {
			q := a.s.versions
			q.transfer.Add(1)
			defer func() { q.lastTransfer.Store(time.Now().Unix()); q.transfer.Add(-1) }()
		}
		a.move.forward(w, r, "", adminMoveRequest{})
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
	case path == "/preflight" && r.Method == "POST":
		m.control(w, r, m.preflight)
	case path == "/batches" && r.Method == "POST":
		m.control(w, r, m.batches)
	case path == "/status" && r.Method == "POST":
		m.control(w, r, m.batchStatus)
	case path == "/seal" && r.Method == "POST":
		m.control(w, r, m.seal)
	case path == "/publish" && r.Method == "POST":
		m.control(w, r, m.publish)
	case path == "/receipt" && r.Method == "POST":
		m.control(w, r, m.receipt)
	case path == "/pause" && r.Method == "POST":
		m.control(w, r, m.pause)
	case path == "/resume" && r.Method == "POST":
		m.control(w, r, m.resume)
	case path == "/cancel" && r.Method == "POST":
		m.control(w, r, m.cancel)
	case path == "/cleanup-check" && r.Method == "POST":
		m.control(w, r, m.cleanupCheck)
	case path == "/cleanup-result" && r.Method == "POST":
		m.control(w, r, m.cleanupResult)
	case path == "/chunk" && r.Method == "PUT":
		m.chunk(w, r)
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
	Protocol         int                      `json:"protocol"`
	RequestID        string                   `json:"requestId"`
	DirID            string                   `json:"dirId,omitempty"`
	Cursor           string                   `json:"cursor,omitempty"`
	PageSize         int                      `json:"pageSize,omitempty"`
	BatchID          string                   `json:"batchId,omitempty"`
	FileID           string                   `json:"fileId,omitempty"`
	Digest           string                   `json:"digest,omitempty"`
	PreflightID      string                   `json:"preflightId,omitempty"`
	Challenge        string                   `json:"challenge,omitempty"`
	Manifest         string                   `json:"manifest,omitempty"` // 冻结清单规范字节的 base64
	Revision         int64                    `json:"revision,omitempty"`
	Size             int64                    `json:"size,omitempty"`
	SHA256           string                   `json:"sha256,omitempty"`
	Files            []moveproto.ManifestFile `json:"files,omitempty"`
	Mode             string                   `json:"mode,omitempty"` // copy 或 move；缺省 copy
	ReceiptID        string                   `json:"receiptId,omitempty"`
	ActionID         string                   `json:"actionId,omitempty"`
	Result           string                   `json:"result,omitempty"`
	ExpectedIdentity string                   `json:"expectedIdentity,omitempty"`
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

// moveMapErr 把助手错误映射为协议状态与错误码。消息只用安全说明。
func moveMapErr(err error) (int, moveproto.Code, int64) {
	switch {
	case errors.Is(err, io.ErrUnexpectedEOF):
		return http.StatusServiceUnavailable, moveproto.Retryable, 1000
	case errors.Is(err, movesink.ErrInvalid):
		return 400, moveproto.Invalid, 0
	case errors.Is(err, movesink.ErrQuota):
		return 403, moveproto.Quota, 60000
	case errors.Is(err, movesink.ErrNoSpace):
		return 507, moveproto.NoSpace, 0
	case errors.Is(err, movesink.ErrNameConflict):
		return 409, moveproto.NameConflict, 0
	case errors.Is(err, movesink.ErrManifest):
		return 409, moveproto.ManifestConflict, 0
	case errors.Is(err, movesink.ErrOffset):
		return 409, moveproto.OffsetConflict, 0
	case errors.Is(err, movesink.ErrHash):
		return 409, moveproto.HashMismatch, 0
	case errors.Is(err, movesink.ErrSync):
		return 500, moveproto.SyncFailed, 0
	case errors.Is(err, movesink.ErrPlayback):
		return 429, moveproto.PlaybackBusy, 2000
	case errors.Is(err, movesink.ErrNotFound):
		return 404, moveproto.Invalid, 0
	case errors.Is(err, movesink.ErrState):
		return 409, moveproto.Busy, 1000
	case errors.Is(err, movesink.ErrStaging):
		return 403, moveproto.Denied, 0
	case errors.Is(err, movesink.ErrOffline):
		return 503, moveproto.Offline, 5000
	case errors.Is(err, movesink.ErrVolumeChanged):
		return 409, moveproto.VolumeChanged, 0
	case errors.Is(err, movesink.ErrDirChanged):
		return 409, moveproto.DirChanged, 0
	case errors.Is(err, movesink.Revoked):
		return 401, moveproto.Revoked, 0
	case errors.Is(err, movesink.Expired):
		return 401, moveproto.AuthExpired, 0
	case errors.Is(err, movesink.ErrDenied):
		return 403, moveproto.Denied, 0
	default:
		return 500, moveproto.Retryable, 2000
	}
}

func moveOpFail(w http.ResponseWriter, requestID string, err error) {
	status, code, retry := moveMapErr(err)
	moveFail(w, requestID, status, code, retry)
}

func (m *moveService) preflight(w http.ResponseWriter, r *http.Request, device movesink.Device, c moveControl) {
	mode := c.Mode
	if mode == "" {
		mode = "copy"
	}
	p, err := m.sink.Preflight(device.ID, c.DirID, c.Files, mode)
	if err != nil {
		// 冲突/空间/额度也返回预检结果供界面解释。
		if p.PreflightID != "" || len(p.Conflicts) > 0 {
			status, code, retry := moveMapErr(err)
			reply(w, status, map[string]any{"requestId": c.RequestID, "code": code,
				"message": code.SafeMessage(), "retryAfterMs": retry, "preflight": p})
			return
		}
		moveOpFail(w, c.RequestID, err)
		return
	}
	reply(w, 200, map[string]any{"requestId": c.RequestID, "code": moveproto.OK, "preflight": p})
}

func (m *moveService) batches(w http.ResponseWriter, r *http.Request, device movesink.Device, c moveControl) {
	raw, err := base64.StdEncoding.DecodeString(c.Manifest)
	if err != nil {
		moveFail(w, c.RequestID, 400, moveproto.Invalid, 0)
		return
	}
	mode := c.Mode
	if mode == "" {
		mode = "copy"
	}
	st, err := m.sink.CreateBatch(device.ID, c.DirID, raw, c.Digest, c.PreflightID, mode)
	if err != nil {
		moveOpFail(w, c.RequestID, err)
		return
	}
	reply(w, 200, map[string]any{"requestId": c.RequestID, "code": moveproto.OK, "status": st})
}

func (m *moveService) batchStatus(w http.ResponseWriter, r *http.Request, device movesink.Device, c moveControl) {
	st, err := m.sink.Status(device.ID, c.BatchID)
	if err != nil {
		moveOpFail(w, c.RequestID, err)
		return
	}
	cleanup, _ := m.sink.CleanupOverview(c.BatchID)
	reply(w, 200, map[string]any{"requestId": c.RequestID, "code": moveproto.OK, "status": st, "cleanup": cleanup})
}

func (m *moveService) seal(w http.ResponseWriter, r *http.Request, device movesink.Device, c moveControl) {
	st, err := m.sink.Seal(device.ID, c.BatchID, c.FileID, c.Size, c.SHA256)
	if err != nil {
		moveOpFail(w, c.RequestID, err)
		return
	}
	reply(w, 200, map[string]any{"requestId": c.RequestID, "code": moveproto.OK, "status": st})
}

func (m *moveService) publish(w http.ResponseWriter, r *http.Request, device movesink.Device, c moveControl) {
	opID, err := m.sink.Publish(device.ID, c.BatchID, c.Digest, c.Revision)
	if err != nil {
		moveOpFail(w, c.RequestID, err)
		return
	}
	reply(w, 200, map[string]any{"requestId": c.RequestID, "code": moveproto.OK, "opId": opID})
}

func (m *moveService) receipt(w http.ResponseWriter, r *http.Request, device movesink.Device, c moveControl) {
	rec, err := m.sink.Receipt(device.ID, c.BatchID, c.Digest, c.Challenge)
	if err != nil {
		moveOpFail(w, c.RequestID, err)
		return
	}
	reply(w, 200, map[string]any{"requestId": c.RequestID, "code": moveproto.OK, "receipt": rec})
}

func (m *moveService) pause(w http.ResponseWriter, r *http.Request, device movesink.Device, c moveControl) {
	m.transition(w, device, c, "pause")
}
func (m *moveService) resume(w http.ResponseWriter, r *http.Request, device movesink.Device, c moveControl) {
	m.transition(w, device, c, "resume")
}
func (m *moveService) cancel(w http.ResponseWriter, r *http.Request, device movesink.Device, c moveControl) {
	m.transition(w, device, c, "cancel")
}

// cleanupCheck 签发单文件在线清理许可（短请求启动核验，轮询取许可）。
func (m *moveService) cleanupCheck(w http.ResponseWriter, r *http.Request, device movesink.Device, c moveControl) {
	res, err := m.sink.CleanupCheck(device.ID, c.BatchID, c.ReceiptID, c.FileID, c.Challenge, c.ExpectedIdentity)
	if err != nil {
		moveOpFail(w, c.RequestID, err)
		return
	}
	reply(w, 200, map[string]any{"requestId": c.RequestID, "code": moveproto.OK, "cleanup": res})
}

// cleanupResult 记录清理结果，仅作对账与保护副本生命周期管理。
func (m *moveService) cleanupResult(w http.ResponseWriter, r *http.Request, device movesink.Device, c moveControl) {
	sum, err := m.sink.CleanupResult(device.ID, c.BatchID, c.FileID, c.ActionID, c.Result)
	if err != nil {
		moveOpFail(w, c.RequestID, err)
		return
	}
	reply(w, 200, map[string]any{"requestId": c.RequestID, "code": moveproto.OK, "cleanup": sum})
}

func (m *moveService) transition(w http.ResponseWriter, device movesink.Device, c moveControl, action string) {
	var st moveproto.BatchStatus
	var err error
	switch action {
	case "pause":
		st, err = m.sink.Pause(device.ID, c.BatchID, c.Revision)
	case "resume":
		st, err = m.sink.Resume(device.ID, c.BatchID, c.Revision)
	default:
		st, err = m.sink.Cancel(device.ID, c.BatchID, c.Revision)
	}
	if err != nil {
		moveOpFail(w, c.RequestID, err)
		return
	}
	reply(w, 200, map[string]any{"requestId": c.RequestID, "code": moveproto.OK, "status": st})
}

// chunk 接收原始二进制分块。元数据在固定头中，正文禁止压缩与多段封装。
func (m *moveService) chunk(w http.ResponseWriter, r *http.Request) {
	device, status, code := m.authenticate(r)
	if status != 0 {
		moveFail(w, "", status, code, 0)
		return
	}
	if len(r.TransferEncoding) > 0 || r.Header.Get("Content-Encoding") != "" {
		moveFail(w, "", 400, moveproto.Invalid, 0)
		return
	}
	one := func(name string) (string, bool) {
		v := r.Header.Values(name)
		if len(v) != 1 || v[0] == "" {
			return "", false
		}
		return v[0], true
	}
	batch, ok1 := one(moveproto.HeaderBatch)
	file, ok2 := one(moveproto.HeaderFile)
	epoch, ok3 := one(moveproto.HeaderEpoch)
	offsetStr, ok4 := one(moveproto.HeaderOffset)
	lengthStr, ok5 := one(moveproto.HeaderLength)
	digest, ok6 := one(moveproto.HeaderSHA256)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 {
		moveFail(w, "", 400, moveproto.Invalid, 0)
		return
	}
	offset, err1 := strconv.ParseInt(offsetStr, 10, 64)
	length, err2 := strconv.ParseInt(lengthStr, 10, 64)
	if err1 != nil || err2 != nil || offset < 0 || length <= 0 || length > moveproto.MaxChunk || r.ContentLength != length {
		moveFail(w, "", 400, moveproto.Invalid, 0)
		return
	}
	h := movesink.ChunkHeader{BatchID: batch, FileID: file, Epoch: epoch, Offset: offset, Length: length, SHA256: digest}
	body := http.MaxBytesReader(w, r.Body, length+1)
	res, err := m.sink.Chunk(device.ID, h, body)
	if err != nil {
		moveOpFail(w, "", err)
		return
	}
	reply(w, 200, map[string]any{"code": moveproto.OK,
		"durableOffset": res.DurableOffset, "digest": res.Digest, "replay": res.Replay})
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
	if op == "move-pair" || op == "move-desktop" {
		a.approveComputer(w, r, req, op == "move-desktop")
		return
	}
	if m.bridge != nil {
		m.forward(w, r, op, req)
		return
	}
	switch op {
	case "move-status":
		m.mu.Lock()
		settings := m.settings
		m.mu.Unlock()
		devices, _ := m.sink.Devices()
		enrollments, _ := m.sink.Enrollments()
		batches, _ := m.sink.AdminBatches()
		stagingBytes, err := m.sink.StagingUsage()
		if err != nil {
			fail(w, 500)
			return
		}
		if batches == nil {
			batches = []movesink.AdminBatch{}
		}
		overview := m.sink.Overview()
		binding := m.relayBinding()
		fingerprint := ""
		if binding != nil {
			fingerprint = binding.Fingerprint
		}
		month, used, reserved, limit := m.sink.QuotaOverview()
		reply(w, 200, map[string]any{
			"enabled": settings.Enabled, "settings": settings,
			"instance": m.sink.Instance(), "volumeId": m.sink.VolumeID(),
			"epoch": m.sink.Epoch(), "scopeId": m.sink.ScopeID(),
			"writable": m.sink.Writable(), "freeBytes": overview.FreeBytes,
			"devices": devices, "enrollments": enrollments, "batches": batches, "stagingBytes": stagingBytes,
			"relayBound": binding != nil, "fingerprint": fingerprint,
			"quota": map[string]any{"month": month, "used": used, "reserved": reserved, "limit": limit},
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
		if req.Scope != "" {
			next.Scope = req.Scope
		}
		next.ConfigVersion++
		save := func() error { return putPrivate(filepath.Join(m.dir, "move.json"), next) }
		if next.Scope != m.settings.Scope {
			if err := m.sink.ChangeScope(next.Scope, save); err != nil {
				if errors.Is(err, movesink.ErrDenied) || errors.Is(err, movesink.ErrDirChanged) {
					fail(w, 400)
				} else {
					fail(w, 500)
				}
				return
			}
		} else if err := save(); err != nil {
			fail(w, 500)
			return
		}
		m.settings = next
		m.applyPolicy()
		reply(w, 200, map[string]any{"settings": next})
	case "move-enroll":
		m.mu.Lock()
		defer m.mu.Unlock()
		if req.PairCode != "" {
			if !m.settings.Enabled || !m.sink.Writable() || req.ConfigVersion != m.settings.ConfigVersion {
				fail(w, 409)
				return
			}
			req.Scope = m.settings.Scope
		}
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
	case "move-batch":
		// 已登录管理员主动展开本地详情：相对目录与文件进度。
		if req.Batch == "" {
			fail(w, 400)
			return
		}
		d, err := m.sink.AdminBatchDetail(req.Batch)
		if err != nil {
			status, _, _ := moveMapErr(err)
			fail(w, status)
			return
		}
		reply(w, 200, map[string]any{"batch": d})
	case "move-maintenance":
		// 仅允许核对与清理明确归属的未提交暂存，或释放已过保留期的保护副本；
		// 不能传任意文件路径。
		if req.Batch == "" {
			fail(w, 400)
			return
		}
		switch req.Action {
		case "cleanup-staging":
			if err := m.sink.CleanupStaging(req.Batch); err != nil {
				status, _, _ := moveMapErr(err)
				fail(w, status)
				return
			}
			w.WriteHeader(204)
		case "release-protect":
			n, err := m.sink.ReleaseProtect(req.Batch)
			if err != nil {
				status, _, _ := moveMapErr(err)
				fail(w, status)
				return
			}
			reply(w, 200, map[string]any{"released": n})
		default:
			fail(w, 400)
		}
	default:
		fail(w, 404)
	}
}

// relayBinding 读取当前中转绑定与家庭端点证书，构造绑定文件骨架。
// 只含公开材料；一次性秘密在签发时填入。
func (m *moveService) relayBinding() *moveproto.Binding {
	if m.public != nil {
		public := *m.public
		if m.sink != nil {
			public.Instance = m.sink.Instance()
		}
		return &public
	}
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
	instance := ""
	if m.sink != nil {
		instance = m.sink.Instance()
	}
	return &moveproto.Binding{
		Protocol: moveproto.Version, Instance: instance,
		RelayHost: cfg.Link.IP, RelayPort: cfg.Link.RelayPort(),
		Certificate: base64.StdEncoding.EncodeToString(id.DER),
		Fingerprint: moveproto.Fingerprint(id.DER),
	}
}

// adminMoveRequest 是管理面搬移操作的请求字段。
type adminMoveRequest struct {
	PairCode         string `json:"pairCode"`
	Alias            string `json:"alias"`
	Scope            string `json:"scope"`
	Device           string `json:"device"`
	Enrollment       string `json:"enrollment"`
	Batch            string `json:"batch"`
	Action           string `json:"action"`
	Enabled          *bool  `json:"enabled"`
	MaxMbps          int    `json:"maxMbps"`
	QuotaGB          *int64 `json:"quotaGB"`
	PlaybackPriority *bool  `json:"playbackPriority"`
	ConfigVersion    int64  `json:"configVersion"`
}
