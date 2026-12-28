package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"liteplay/server/internal/moveproto"
	"liteplay/server/internal/movesource"
)

// engineTLSFixture 起一个真实 TLS 服务承载现有 playbackOnly 入口，
// 并构造与之匹配的绑定文件。引擎不注入 Client，走生产固定信任路径。
func engineTLSFixture(t *testing.T) (*movesource.Engine, *moveService, *httptest.Server, *remoteMeter) {
	t.Helper()
	a, m, tree := moveFixture(t)
	if err := os.MkdirAll(filepath.Join(tree.Target, "剧集"), 0700); err != nil {
		t.Fatal(err)
	}
	meter := &remoteMeter{dir: t.TempDir(), limit: 10 << 30}
	var ts *httptest.Server
	ts = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.playbackOnly(ts.Listener.Addr().String(), meter).ServeHTTP(w, r)
	}))
	// httptest 默认证书是 CA，绑定校验按设计拒绝；改用自签叶子证书。
	leaf, der := engineLeafCert(t)
	ts.TLS = &tls.Config{Certificates: []tls.Certificate{leaf}}
	ts.StartTLS()
	t.Cleanup(ts.Close)
	e, secret, err := m.sink.CreateEnrollment("公司电脑", "", 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	b := moveproto.Binding{
		Protocol: moveproto.Version, Instance: m.sink.Instance(),
		RelayHost: "127.0.0.1", RelayPort: 7099,
		Certificate: base64.StdEncoding.EncodeToString(der),
		Enrollment:  e.ID,
		Secret:      base64.StdEncoding.EncodeToString(secret),
		Expires:     time.Now().Add(10 * time.Minute).UnixMilli(),
		Alias:       "公司电脑",
		Fingerprint: moveproto.Fingerprint(der),
	}
	raw, _ := json.Marshal(b)
	eng, err := movesource.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	eng.Base = ts.URL // 仅覆盖拨号地址；证书校验仍按绑定执行
	if _, err := eng.ImportBinding(raw); err != nil {
		t.Fatal(err)
	}
	return eng, m, ts, meter
}

// B01/B02 端到端：导入 → 兑换 → 能力 → 目录浏览，全程真实 TLS；
// 搬移不消费播放额度；可写目标 CanMove=true（删除闸门在引擎侧逐批把关）。
func TestMoveEngineEndToEnd(t *testing.T) {
	eng, m, _, meter := engineTLSFixture(t)
	st, err := eng.Enroll("公司电脑")
	if err != nil || !st.Enrolled {
		t.Fatalf("兑换失败: %v", err)
	}
	devices, _ := m.sink.Devices()
	if len(devices) != 1 || devices[0].ID != st.DeviceID {
		t.Fatalf("设备登记不符: %+v", devices)
	}
	caps, err := eng.Capabilities()
	if err != nil {
		t.Fatalf("能力查询失败: %v", err)
	}
	if !caps.CanCopy || !caps.CanMove || !caps.Writable {
		t.Fatalf("能力不符: %+v", caps)
	}
	page, err := eng.Dirs("", "")
	if err != nil || len(page.Entries) != 1 || page.Entries[0].Name != "剧集" {
		t.Fatalf("目录浏览失败: %v %+v", err, page)
	}
	// 进入子目录。
	sub, err := eng.Dirs(page.Entries[0].DirID, "")
	if err != nil || len(sub.Breadcrumb) != 2 {
		t.Fatalf("子目录失败: %v %+v", err, sub)
	}
	// 播放计量不受污染。
	if stats := meter.window(time.Now()); stats.Requests != 0 {
		t.Fatalf("搬移污染播放计数: %+v", stats)
	}
	meter.Lock()
	used := meter.state.Used
	meter.Unlock()
	if used != 0 {
		t.Fatalf("搬移消费播放额度 %d", used)
	}
}

// A05/A07：指纹不符立即拒绝；错误证书与明文端点 TLS 拒绝；撤销后拒绝。
func TestMoveEnginePinTLSAndRevoke(t *testing.T) {
	eng, m, ts, _ := engineTLSFixture(t)
	st, err := eng.Enroll("公司电脑")
	if err != nil {
		t.Fatal(err)
	}
	// 指纹不符：本地即拒绝，不发起连接。
	pubPath := filepath.Join(eng.Dir, "binding.json")
	pub, _ := os.ReadFile(pubPath)
	var saved movesource.BindingState
	if err := json.Unmarshal(pub, &saved); err != nil {
		t.Fatal(err)
	}
	other := engineOtherCert(t)
	saved.Binding.Certificate = base64.StdEncoding.EncodeToString(other)
	tampered, _ := json.Marshal(saved)
	if err := os.WriteFile(pubPath, tampered, 0600); err != nil {
		t.Fatal(err)
	}
	_, err = eng.Capabilities()
	var pe *movesource.Error
	if !errors.As(err, &pe) || pe.Code != moveproto.PinChanged {
		t.Fatalf("指纹不符应为 PIN_CHANGED，实际 %v", err)
	}
	// 恢复绑定。
	if err := os.WriteFile(pubPath, pub, 0600); err != nil {
		t.Fatal(err)
	}
	// 错误证书的服务端：TLS 校验失败。
	ts2 := httptest.NewTLSServer(http.NotFoundHandler())
	defer ts2.Close()
	eng.Base = ts2.URL
	_, err = eng.Capabilities()
	if !errors.As(err, &pe) || pe.Code != moveproto.Retryable {
		t.Fatalf("错误证书应拒绝，实际 %v", err)
	}
	// 明文端点：固定信任 TLS 客户端拒绝。
	plain := httptest.NewServer(http.NotFoundHandler())
	defer plain.Close()
	eng.Base = plain.URL
	if _, err = eng.Capabilities(); err == nil {
		t.Fatal("明文端点未拒绝")
	}
	// 恢复正确端点后撤销设备。
	eng.Base = ts.URL
	if _, err := eng.Capabilities(); err != nil {
		t.Fatalf("恢复端点失败: %v", err)
	}
	if err := m.sink.RevokeDevice(st.DeviceID); err != nil {
		t.Fatal(err)
	}
	_, err = eng.Capabilities()
	if !errors.As(err, &pe) || pe.Code != moveproto.Revoked {
		t.Fatalf("撤销后应为 REVOKED，实际 %v", err)
	}
}

// engineLeafCert 生成自签叶子证书（SAN 127.0.0.1，非 CA），仅测试用。
func engineLeafCert(t *testing.T) (tls.Certificate, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "liteplay-home-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, der
}

// engineOtherCert 生成另一张自签名证书，用于指纹/证书变化测试。
func engineOtherCert(t *testing.T) []byte {
	t.Helper()
	_, der := engineLeafCert(t)
	return der
}
