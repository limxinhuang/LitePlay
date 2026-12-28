package movesource

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"liteplay/server/internal/moveproto"
)

// testCert 生成自签名端点证书（SAN 127.0.0.1），仅测试用。
func testCert(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "liteplay-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

func makeBinding(t *testing.T, der []byte, now time.Time) ([]byte, []byte) {
	t.Helper()
	var secret [32]byte
	rand.Read(secret[:])
	b := moveproto.Binding{
		Protocol: moveproto.Version, Instance: "instance-test0000000000000001",
		RelayHost: "127.0.0.1", RelayPort: 7099,
		Certificate: base64.StdEncoding.EncodeToString(der),
		Enrollment:  "enroll-test000000000000000001",
		Secret:      base64.StdEncoding.EncodeToString(secret[:]),
		Expires:     now.Add(10 * time.Minute).UnixMilli(),
		Alias:       "测试范围",
		Fingerprint: moveproto.Fingerprint(der),
	}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return raw, secret[:]
}

// B03：导入校验。合法导入后秘密受保护且不进公开记录；
// 过期、指纹不符、未知字段、超限、错误端口一律拒绝。
func TestImportBindingValidation(t *testing.T) {
	now := time.Now()
	der := testCert(t)
	raw, secret := makeBinding(t, der, now)
	e, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st, err := e.ImportBinding(raw)
	if err != nil {
		t.Fatalf("合法导入失败: %v", err)
	}
	if st.Binding.Secret != "" || st.Enrolled {
		t.Fatal("公开记录含秘密或状态错误")
	}
	// 秘密受保护存储，可还原；公开文件不含秘密。
	protected, err := os.ReadFile(e.path("secret.bin"))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := e.Unprotect(protected)
	if err != nil || string(plain) != string(secret) {
		t.Fatalf("保护还原失败: %v", err)
	}
	pub, _ := os.ReadFile(e.path("binding.json"))
	if strings.Contains(string(pub), base64.StdEncoding.EncodeToString(secret)) {
		t.Fatal("公开记录泄漏秘密")
	}
	// 过期。
	expired, _ := makeBinding(t, der, now.Add(-20*time.Minute))
	if _, err := e.ImportBinding(expired); err == nil {
		t.Fatal("过期绑定未拒绝")
	}
	// 指纹不符。
	var b moveproto.Binding
	json.Unmarshal(raw, &b)
	b.Fingerprint = "0000-0000-0000-0000"
	tampered, _ := json.Marshal(b)
	if _, err := e.ImportBinding(tampered); err == nil {
		t.Fatal("指纹不符未拒绝")
	}
	// 未知字段。
	if _, err := e.ImportBinding([]byte(strings.TrimSuffix(string(raw), "}") + `,"extra":1}`)); err == nil {
		t.Fatal("未知字段未拒绝")
	}
	// 超限。
	if _, err := e.ImportBinding(make([]byte, moveproto.MaxBindingBytes+1)); err == nil {
		t.Fatal("超限未拒绝")
	}
	// 错误端口。
	b.Fingerprint = moveproto.Fingerprint(der)
	b.RelayPort = 8080
	wrongPort, _ := json.Marshal(b)
	if _, err := e.ImportBinding(wrongPort); err == nil {
		t.Fatal("错误端口未拒绝")
	}
}

// fakeSink 是测试用接收端：记录兑换次数与凭据摘要，
// 可模拟响应丢失（hijack 后关闭）、撤销与瞬时不可用。
type fakeSink struct {
	mu       sync.Mutex
	enrolls  int
	digest   string
	enrollOK bool   // true 时正常应答兑换
	capsMode string // ok / revoked / down
}

func (f *fakeSink) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/move/v1/enroll":
			body, _ := io.ReadAll(r.Body)
			var q struct {
				CredentialDigest string `json:"credentialDigest"`
				DeviceID         string `json:"deviceId"`
			}
			if json.Unmarshal(body, &q) != nil {
				t.Error("兑换请求解码失败")
			}
			f.mu.Lock()
			f.enrolls++
			f.digest = q.CredentialDigest
			ok := f.enrollOK
			f.mu.Unlock()
			if !ok {
				// 服务端已消费，但响应丢失。
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						conn.Close()
						return
					}
				}
				t.Error("无法模拟响应丢失")
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"code": "OK",
				"device": moveproto.Device{ID: q.DeviceID, Alias: "电脑"}})
		case "/move/v1/capabilities":
			f.mu.Lock()
			mode, digest := f.capsMode, f.digest
			f.mu.Unlock()
			if mode == "down" {
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						conn.Close()
						return
					}
				}
			}
			token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			sum := sha256.Sum256([]byte(token))
			if base64.StdEncoding.EncodeToString(sum[:]) != digest {
				w.WriteHeader(401)
				json.NewEncoder(w).Encode(moveproto.Fail("x", moveproto.Denied, 0))
				return
			}
			if mode == "revoked" {
				w.WriteHeader(401)
				json.NewEncoder(w).Encode(moveproto.Fail("x", moveproto.Revoked, 0))
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"code": "OK",
				"capabilities": moveproto.Capabilities{
					VolumeAlias: "测试盘", CanCopy: true,
					RootDirID: "dir-root-test0000000000000001",
				}})
		case "/move/v1/dirs":
			json.NewEncoder(w).Encode(map[string]any{"code": "OK",
				"page": moveproto.DirPage{
					DirID:      "dir-root-test0000000000000001",
					Breadcrumb: []moveproto.Crumb{{DirID: "dir-root-test0000000000000001", Name: "媒体盘"}},
					Entries:    []moveproto.DirEntry{{DirID: "dir-child-test000000000000001", Name: "剧集"}},
				}})
		default:
			w.WriteHeader(404)
		}
	})
}

func newTestEngine(t *testing.T, f *fakeSink) (*Engine, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	e, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.Client = srv.Client()
	e.Base = srv.URL
	return e, srv
}

// A04：兑换响应丢失后不重复签发。先持久化凭据再发送；
// 瞬时网络失败保留待确认状态；身份核实后清除一次性秘密。
func TestEnrollLostResponseRecovery(t *testing.T) {
	f := &fakeSink{capsMode: "ok"}
	e, _ := newTestEngine(t, f)
	der := testCert(t)
	raw, _ := makeBinding(t, der, time.Now())
	if _, err := e.ImportBinding(raw); err != nil {
		t.Fatal(err)
	}
	// 第一次：服务端消费但响应丢失。
	_, err := e.Enroll("电脑")
	var pe *Error
	if !errors.As(err, &pe) || pe.Code != moveproto.Retryable {
		t.Fatalf("首次兑换应为可重试错误，实际 %v", err)
	}
	if _, err := os.Stat(e.path("token.bin")); err != nil {
		t.Fatal("凭据未先行持久化")
	}
	st, _ := e.LoadBinding()
	if st.Enrolled || st.DeviceID == "" {
		t.Fatal("待确认状态错误")
	}
	// 第二次：能力查询瞬时不可用，仍保留待确认。
	f.mu.Lock()
	f.capsMode = "down"
	f.mu.Unlock()
	_, err = e.Enroll("电脑")
	if !errors.As(err, &pe) || pe.Code != moveproto.Retryable {
		t.Fatalf("瞬时失败应可重试，实际 %v", err)
	}
	// 第三次：身份核实成功，不重复兑换。
	f.mu.Lock()
	f.capsMode = "ok"
	f.mu.Unlock()
	st, err = e.Enroll("电脑")
	if err != nil || !st.Enrolled {
		t.Fatalf("恢复失败: %v", err)
	}
	f.mu.Lock()
	n := f.enrolls
	f.mu.Unlock()
	if n != 1 {
		t.Fatalf("重复兑换 %d 次", n)
	}
	if _, err := os.Stat(e.path("secret.bin")); !os.IsNotExist(err) {
		t.Fatal("恢复后一次性秘密未清除")
	}
	// 已兑换后再调用直接返回，不再发请求。
	if _, err := e.Enroll("电脑"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	n = f.enrolls
	f.mu.Unlock()
	if n != 1 {
		t.Fatalf("已兑换仍发起兑换 %d", n)
	}
	// 目录浏览走能力根引用。
	page, err := e.Dirs("", "")
	if err != nil || len(page.Entries) != 1 || page.Entries[0].Name != "剧集" {
		t.Fatalf("目录浏览失败: %v %+v", err, page)
	}
}

// A07：恢复期间凭据已被撤销 → 明确拒绝，不无限重试。
func TestEnrollRecoveryRevoked(t *testing.T) {
	f := &fakeSink{capsMode: "revoked"}
	e, _ := newTestEngine(t, f)
	der := testCert(t)
	raw, _ := makeBinding(t, der, time.Now())
	if _, err := e.ImportBinding(raw); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Enroll("电脑"); err == nil {
		t.Fatal("首次兑换应失败（响应丢失）")
	}
	_, err := e.Enroll("电脑")
	var pe *Error
	if !errors.As(err, &pe) || pe.Code != moveproto.Denied {
		t.Fatalf("撤销后应拒绝，实际 %v", err)
	}
	f.mu.Lock()
	n := f.enrolls
	f.mu.Unlock()
	if n != 1 {
		t.Fatalf("重复兑换 %d", n)
	}
}

// 别名校验先于网络与持久化。
func TestEnrollAliasValidation(t *testing.T) {
	f := &fakeSink{capsMode: "ok", enrollOK: true}
	e, _ := newTestEngine(t, f)
	der := testCert(t)
	raw, _ := makeBinding(t, der, time.Now())
	if _, err := e.ImportBinding(raw); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Enroll(""); err == nil {
		t.Fatal("空别名未拒绝")
	}
	if _, err := e.Enroll(strings.Repeat("长", 33)); err == nil {
		t.Fatal("超长别名未拒绝")
	}
	if _, err := os.Stat(e.path("token.bin")); !os.IsNotExist(err) {
		t.Fatal("校验失败仍写入凭据")
	}
	f.mu.Lock()
	n := f.enrolls
	f.mu.Unlock()
	if n != 0 {
		t.Fatal("校验失败仍发起兑换")
	}
}

// Forget 清除全部本机状态。
func TestForget(t *testing.T) {
	f := &fakeSink{capsMode: "ok", enrollOK: true}
	e, _ := newTestEngine(t, f)
	der := testCert(t)
	raw, _ := makeBinding(t, der, time.Now())
	if _, err := e.ImportBinding(raw); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Enroll("电脑"); err != nil {
		t.Fatal(err)
	}
	if err := e.Forget(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"binding.json", "secret.bin", "token.bin"} {
		if _, err := os.Stat(e.path(name)); !os.IsNotExist(err) {
			t.Fatalf("%s 未清除", name)
		}
	}
	if _, err := e.LoadBinding(); err == nil {
		t.Fatal("清除后仍可读取绑定")
	}
}

func TestReusePinnedClient(t *testing.T) {
	e, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bind := func() *http.Client {
		raw, _ := makeBinding(t, testCert(t), time.Now())
		if _, err := e.ImportBinding(raw); err != nil {
			t.Fatal(err)
		}
		c, _, err := e.client()
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	first := bind()
	if again, _, err := e.ForSource(nil).client(); err != nil || again != first {
		t.Fatal("未复用中转连接池", err)
	}
	if first == bind() {
		t.Fatal("换证后仍复用旧连接池")
	}
	if err := writePrivate(e.path("token.bin"), []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	e.Protect = func([]byte) ([]byte, error) { return nil, errors.New("fixture") }
	raw, _ := makeBinding(t, testCert(t), time.Now())
	if _, err := e.ImportBinding(raw); err == nil {
		t.Fatal("应拒绝导入")
	}
	if b, err := os.ReadFile(e.path("token.bin")); err != nil || string(b) != "fixture" {
		t.Fatal("保护新凭据失败后原凭据丢失")
	}
}
