// Package movesource 实现 Windows 发送端引擎：绑定导入、一次性兑换、
// 受保护凭据存储、能力与目录浏览、分块传输，以及受整批删除闸门约束的
// 搬移源清理（仅 Windows，契约 5.2/5.3）。平台相关的凭据保护与文件操作
// 由构建标签隔离；本包不持有树莓派写盘句柄。
package movesource

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"liteplay/server/internal/moveproto"
)

// Error 是协议错误。Code 供界面分类，Message 是安全中文说明。
type Error struct {
	Code         moveproto.Code
	Status       int
	Message      string
	RetryAfterMs int64
}

func (e *Error) Error() string { return e.Message }

// Engine 是当前用户模式的发送端引擎。Dir 是项目外的状态目录。
// Protect/Unprotect 由运行平台提供（Windows 为 DPAPI）。
type Engine struct {
	// 只有源文件操作需要临时使用调用者身份。账本与 DPAPI 始终使用宿主身份。
	sourceUser func(func() error) error
	pool       *clientPool
	Dir        string
	Now        func() time.Time
	Protect    func([]byte) ([]byte, error)
	Unprotect  func([]byte) ([]byte, error)
	// Client 与 Base 仅供测试注入；生产为 nil/空，按绑定证书构造固定信任 TLS，
	// 端点取自绑定文件。Base 只允许在测试中覆盖拨号地址，不放宽证书校验。
	Client *http.Client
	Base   string
}

// New 创建引擎。状态目录不存在时创建（0700）。
func New(dir string) (*Engine, error) {
	if dir == "" {
		return nil, errors.New("缺少状态目录")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	e := &Engine{pool: new(clientPool), Dir: dir, Now: time.Now, Protect: protect, Unprotect: unprotect}
	return e, nil
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Engine) path(name string) string { return filepath.Join(e.Dir, name) }

func writePrivate(name string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(name), ".move-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}

// BindingState 是导入后的公开绑定信息（不含一次性秘密）。
type BindingState struct {
	NeedsReview bool              `json:"needsReview,omitempty"`
	Binding     moveproto.Binding `json:"binding"`
	ImportedAt  int64             `json:"importedAt"`
	DeviceID    string            `json:"deviceId,omitempty"`
	DeviceAlias string            `json:"deviceAlias,omitempty"`
	Enrolled    bool              `json:"enrolled"`
}

// LoadBinding 读取已导入的绑定。
func (e *Engine) LoadBinding() (*BindingState, error) {
	raw, err := os.ReadFile(e.path("binding.json"))
	if err != nil {
		return nil, errors.New("尚未导入绑定文件")
	}
	var st BindingState
	if json.Unmarshal(raw, &st) != nil {
		return nil, errors.New("绑定记录损坏")
	}
	return &st, nil
}

// ImportBinding 校验并导入一次性绑定文件。只接受受限大小的固定格式；
// 校验版本、有效期、端点、证书 SAN 与指纹。不自动扫描目录或发起传输。
func (e *Engine) ImportBinding(raw []byte) (*BindingState, error) {
	return e.importBinding(raw, false)
}

// Accept the short-lived grant while Windows is unattended. Do not release
// device credentials for any authorized operation before the owner checks
// the home certificate through the independent local admin panel.
func (e *Engine) AcceptPair(raw []byte) (*BindingState, error) {
	if _, err := os.Stat(e.path("binding.json")); !os.IsNotExist(err) {
		return nil, errors.New("本机已有绑定，请先核对")
	}
	st, err := e.importBinding(raw, true)
	if err != nil {
		return nil, err
	}
	return e.Enroll(st.Binding.Alias)
}

func (e *Engine) ConfirmPair(fingerprint string) (*BindingState, error) {
	st, err := e.LoadBinding()
	if err != nil || !st.NeedsReview || fingerprint == "" || st.Binding.Fingerprint != fingerprint {
		return nil, errors.New("请核对本次配对信息")
	}
	st.NeedsReview = false
	data, _ := json.Marshal(st)
	if err := writePrivate(e.path("binding.json"), data); err != nil {
		return nil, err
	}
	return e.Enroll(st.Binding.Alias)
}
func (e *Engine) importBinding(raw []byte, pending bool) (*BindingState, error) {
	b, err := moveproto.ParseBinding(raw, e.now().UnixMilli())
	if err != nil {
		return nil, err
	}
	secret, err := base64.StdEncoding.DecodeString(b.Secret)
	if err != nil || len(secret) != 32 {
		return nil, errors.New("绑定秘密无效")
	}
	protected, err := e.Protect(secret)
	if err != nil {
		return nil, errors.New("无法保护绑定秘密")
	}
	if err := os.Remove(e.path("token.bin")); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err := writePrivate(e.path("secret.bin"), protected); err != nil {
		return nil, err
	}
	// 公开记录不含秘密。
	b.Secret = ""
	st := &BindingState{Binding: b, NeedsReview: pending, ImportedAt: e.now().UnixMilli()}
	data, _ := json.Marshal(st)
	if err := writePrivate(e.path("binding.json"), data); err != nil {
		return nil, err
	}
	return st, nil
}

// token 读取受保护的长期凭据。
func (e *Engine) token() (string, error) {
	if st, err := e.LoadBinding(); err != nil || st.NeedsReview {
		return "", errors.New("请先核对家庭服务器指纹")
	}
	raw, err := os.ReadFile(e.path("token.bin"))
	if err != nil {
		return "", errors.New("尚未兑换设备凭据")
	}
	plain, err := e.Unprotect(raw)
	if err != nil {
		return "", errors.New("无法读取受保护凭据")
	}
	return string(plain), nil
}

// 同一绑定下复用中转连接，避免每个分块都占用一条新的反向通道。
type clientPool struct {
	sync.Mutex
	base, host, cert, pin string
	client                *http.Client
}

func (p *clientPool) reset() {
	if p.client != nil {
		p.client.CloseIdleConnections()
		p.client = nil
	}
}

// client 构造固定信任家庭端点证书的 TLS 客户端。不接受跳过验证、
// 任意证书回调、明文 HTTP 或跨主机重定向。
func (e *Engine) client() (*http.Client, string, error) {
	st, err := e.LoadBinding()
	if err != nil {
		return nil, "", err
	}
	base := "https://" + net.JoinHostPort(st.Binding.RelayHost, strconv.Itoa(st.Binding.RelayPort))
	if e.Base != "" {
		base = e.Base
	}
	if e.Client != nil {
		return e.Client, base, nil
	}
	p := e.pool
	p.Lock()
	defer p.Unlock()
	b := st.Binding
	if p.client != nil && p.base == base && p.host == b.RelayHost && p.cert == b.Certificate && p.pin == b.Fingerprint {
		return p.client, base, nil
	}
	p.reset()
	der, err := base64.StdEncoding.DecodeString(st.Binding.Certificate)
	if err != nil {
		return nil, "", errors.New("证书编码无效")
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, "", errors.New("证书无效")
	}
	if moveproto.Fingerprint(der) != st.Binding.Fingerprint {
		return nil, "", &Error{Code: moveproto.PinChanged, Message: moveproto.PinChanged.SafeMessage()}
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	tr := &http.Transport{
		TLSClientConfig:       &tls.Config{RootCAs: roots, ServerName: st.Binding.RelayHost, MinVersion: tls.VersionTLS13},
		ExpectContinueTimeout: 3 * time.Second,
		IdleConnTimeout:       45 * time.Second, MaxIdleConnsPerHost: 1, MaxConnsPerHost: 2,
	}
	p.base, p.host, p.cert, p.pin = base, b.RelayHost, b.Certificate, b.Fingerprint
	p.client = &http.Client{Transport: tr, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return p.client, base, nil
}

// call 发送控制请求。out 为 nil 时忽略响应体。
func (e *Engine) call(path string, req any, out any, auth bool) error {
	client, base, err := e.client()
	if err != nil {
		return err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	httpReq, err := http.NewRequest("POST", base+moveproto.Root+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if auth {
		token, err := e.token()
		if err != nil {
			return err
		}
		httpReq.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return &Error{Code: moveproto.Retryable, Message: "网络不可用，请先查询状态再重试"}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, moveproto.MaxControlBytes))
	if err != nil {
		return &Error{Code: moveproto.Retryable, Message: moveproto.Retryable.SafeMessage()}
	}
	if resp.StatusCode >= 400 {
		var env moveproto.Envelope
		_ = json.Unmarshal(raw, &env)
		code := env.Code
		if code == "" {
			code = moveproto.Retryable
		}
		return &Error{Code: code, Status: resp.StatusCode, Message: env.Message, RetryAfterMs: env.RetryAfterMs}
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// Enroll 完成一次性兑换。先持久化“兑换待确认”与受保护凭据，再发送；
// 响应丢失时先用已有凭据查询身份，不重复签发第二个设备。
func (e *Engine) Enroll(alias string) (*BindingState, error) {
	st, err := e.LoadBinding()
	if err != nil {
		return nil, err
	}
	if st.NeedsReview && st.DeviceID != "" {
		return nil, errors.New("请核对家庭服务器指纹")
	}
	if st.Enrolled {
		return st, nil
	}
	// 已有凭据（上次响应丢失）：先核实身份。
	if token, err := e.token(); err == nil && token != "" {
		if _, err := e.Capabilities(); err == nil {
			st.Enrolled = true
			data, _ := json.Marshal(st)
			if err := writePrivate(e.path("binding.json"), data); err != nil {
				return nil, err
			}
			// 身份确认后同样清除一次性秘密。
			os.Remove(e.path("secret.bin"))
			return st, nil
		} else {
			var pe *Error
			if errors.As(err, &pe) && pe.Code == moveproto.Retryable {
				// 瞬时网络失败：保留待确认状态，稍后重试。
				return nil, err
			}
		}
		// 凭据无效：无法确认兑换，交由管理员撤销重发。
		return nil, &Error{Code: moveproto.Denied, Message: "无法确认兑换结果，请管理员撤销后重新签发绑定"}
	}
	if len([]rune(alias)) == 0 || len([]rune(alias)) > 32 {
		return nil, errors.New("设备别名需为 1 至 32 个字符")
	}
	secretRaw, err := os.ReadFile(e.path("secret.bin"))
	if err != nil {
		return nil, errors.New("绑定秘密缺失，请重新导入")
	}
	secret, err := e.Unprotect(secretRaw)
	if err != nil || len(secret) != 32 {
		return nil, errors.New("绑定秘密无效，请重新导入")
	}
	var deviceBytes [16]byte
	rand.Read(deviceBytes[:])
	deviceID := hex.EncodeToString(deviceBytes[:])
	var tokenBytes [32]byte
	rand.Read(tokenBytes[:])
	token := base64.RawURLEncoding.EncodeToString(tokenBytes[:])
	digest := sha256.Sum256([]byte(token))
	// 先持久化待确认状态与凭据，再发送。
	protected, err := e.Protect([]byte(token))
	if err != nil {
		return nil, errors.New("无法保护设备凭据")
	}
	if err := writePrivate(e.path("token.bin"), protected); err != nil {
		return nil, err
	}
	st.DeviceID = deviceID
	st.DeviceAlias = alias
	data, _ := json.Marshal(st)
	if err := writePrivate(e.path("binding.json"), data); err != nil {
		return nil, err
	}
	req := map[string]any{
		"protocol": moveproto.Version, "requestId": randomRequestID(),
		"enrollment": st.Binding.Enrollment,
		"secret":     base64.StdEncoding.EncodeToString(secret),
		"deviceId":   deviceID, "alias": alias,
		"credentialDigest": base64.StdEncoding.EncodeToString(digest[:]),
		"clientVersion":    "m20-b",
	}
	var resp struct {
		Code   string           `json:"code"`
		Device moveproto.Device `json:"device"`
	}
	if err := e.call("/enroll", req, &resp, false); err != nil {
		// 保留待确认状态；下次 Enroll 先核实身份。
		return nil, err
	}
	st.Enrolled = true
	data, _ = json.Marshal(st)
	if err := writePrivate(e.path("binding.json"), data); err != nil {
		return nil, err
	}
	// 兑换完成后清除一次性秘密。
	os.Remove(e.path("secret.bin"))
	return st, nil
}

func randomRequestID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Capabilities 查询当前卷能力。
func (e *Engine) Capabilities() (moveproto.Capabilities, error) {
	var resp struct {
		Code         string                 `json:"code"`
		Capabilities moveproto.Capabilities `json:"capabilities"`
	}
	req := map[string]any{"protocol": moveproto.Version, "requestId": randomRequestID()}
	var caps moveproto.Capabilities
	if err := e.call("/capabilities", req, &resp, true); err != nil {
		return caps, err
	}
	return resp.Capabilities, nil
}

// Dirs 枚举授权目录。dirID 为空时使用能力响应的根引用。
func (e *Engine) Dirs(dirID, cursor string) (moveproto.DirPage, error) {
	var page moveproto.DirPage
	if dirID == "" {
		caps, err := e.Capabilities()
		if err != nil {
			return page, err
		}
		dirID = caps.RootDirID
	}
	req := map[string]any{"protocol": moveproto.Version, "requestId": randomRequestID(),
		"dirId": dirID, "cursor": cursor}
	var resp struct {
		Code string            `json:"code"`
		Page moveproto.DirPage `json:"page"`
	}
	if err := e.call("/dirs", req, &resp, true); err != nil {
		return page, err
	}
	return resp.Page, nil
}

// Forget 清除本机绑定与凭据（不影响树莓派已发布文件）。
func (e *Engine) Forget() error {
	e.pool.Lock()
	defer e.pool.Unlock()
	e.pool.reset()
	for _, name := range []string{"binding.json", "secret.bin", "token.bin"} {
		if err := os.Remove(e.path(name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// ForSource 返回独立视图，避免并行管道请求之间共享身份。
func (e *Engine) ForSource(asUser func(func() error) error) *Engine {
	clone := *e
	clone.sourceUser = asUser
	return &clone
}

func asSource[T any](e *Engine, op func() (T, error)) (out T, err error) {
	if e.sourceUser == nil {
		return op()
	}
	err = e.sourceUser(func() error { var opErr error; out, opErr = op(); return opErr })
	return out, err
}
