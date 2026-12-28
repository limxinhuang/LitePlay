package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"liteplay/server/internal/moveproto"
	"liteplay/server/internal/movesink"
	"liteplay/server/internal/movetest"
	"liteplay/server/internal/relay"
)

const moveAddr = "127.0.0.1:7099"

func moveFixture(t *testing.T) (*access, *moveService, movetest.Tree) {
	t.Helper()
	s, _, _ := fixture(t)
	a := newAccess(s)
	tree := movetest.NewTree(t)
	m, err := newMoveService(tree.Target, tree.Data, "volume-test00000000000000000001", "测试媒体盘", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.close)
	a.move = m
	m.settings.Enabled = true
	return a, m, tree
}

func moveCall(a *access, method, path, body, token string, meter *remoteMeter) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = moveAddr
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	a.playbackOnly(moveAddr, meter).ServeHTTP(w, req)
	return w
}

func adminLogin(t *testing.T, a *access) *http.Cookie {
	t.Helper()
	a.mu.Lock()
	code, err := a.adminCode.issue(a.now(), 8)
	a.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"code":%q}`, code)
	req := httptest.NewRequest("POST", "/admin/api/login", strings.NewReader(body))
	req.Host = moveAddr
	req.Header.Set("X-LitePlay", "1")
	req.Header.Set("Origin", "http://"+moveAddr)
	w := httptest.NewRecorder()
	a.adminAPI(w, req)
	if w.Code != 204 {
		t.Fatalf("管理登录失败 %d", w.Code)
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == adminCookie {
			return c
		}
	}
	t.Fatal("缺少管理 Cookie")
	return nil
}

func adminCall(t *testing.T, a *access, method, op, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/admin/api/"+op, strings.NewReader(body))
	req.Host = moveAddr
	req.Header.Set("X-LitePlay", "1")
	req.Header.Set("Origin", "http://"+moveAddr)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	a.adminAPI(w, req)
	return w
}

func randomToken() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func randomDeviceID() string {
	var b [16]byte
	rand.Read(b[:])
	return fmt.Sprintf("%x", b)
}

// A01：未配置搬移时无路由；配置但默认关闭时拒绝；播放不受影响。
func TestMoveClosedByDefault(t *testing.T) {
	s, _, _ := fixture(t)
	a := newAccess(s)
	c := pairDevice(t, a)
	if w := moveCall(a, "POST", "/move/v1/capabilities", `{"protocol":1,"requestId":"r1"}`, c.Token, nil); w.Code != 404 {
		t.Fatalf("未配置搬移应 404，实际 %d", w.Code)
	}
	// 播放正常。
	req := httptest.NewRequest("GET", "/folders", nil)
	req.Host = moveAddr
	req.Header.Set("Authorization", "Bearer "+c.Token)
	w := httptest.NewRecorder()
	a.playbackOnly(moveAddr, nil).ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("播放受影响 %d", w.Code)
	}
	// 配置但关闭。
	_, m, tree := moveFixture(t)
	m.settings.Enabled = false
	a2 := newAccess(s)
	a2.move = m
	_ = tree
	if w := moveCall(a2, "POST", "/move/v1/capabilities", `{"protocol":1,"requestId":"r1"}`, c.Token, nil); w.Code != 403 {
		t.Fatalf("关闭时应拒绝，实际 %d", w.Code)
	}
}

// A06：角色矩阵。播放令牌、管理 Cookie、无凭据都不能访问搬移数据面；
// 搬移令牌不能访问播放接口。
func TestMoveAuthMatrix(t *testing.T) {
	a, m, tree := moveFixture(t)
	c := pairDevice(t, a)
	cookie := adminLogin(t, a)
	// 先登记一台搬移设备。
	e, secret, err := m.sink.CreateEnrollment("电脑", "", 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	token := randomToken()
	digest := sha256.Sum256([]byte(token))
	deviceID := randomDeviceID()
	enrollBody, _ := json.Marshal(map[string]any{
		"protocol": 1, "requestId": "e1", "enrollment": e.ID,
		"secret":   base64.StdEncoding.EncodeToString(secret),
		"deviceId": deviceID, "alias": "电脑",
		"credentialDigest": base64.StdEncoding.EncodeToString(digest[:]),
		"clientVersion":    "test",
	})
	if w := moveCall(a, "POST", "/move/v1/enroll", string(enrollBody), "", nil); w.Code != 200 {
		t.Fatalf("兑换失败 %d %s", w.Code, w.Body)
	}
	ctrl := `{"protocol":1,"requestId":"c1"}`
	// 播放令牌 → 搬移：拒绝。
	if w := moveCall(a, "POST", "/move/v1/capabilities", ctrl, c.Token, nil); w.Code != 401 {
		t.Fatalf("播放令牌访问搬移 %d", w.Code)
	}
	// 无凭据 → 拒绝。
	if w := moveCall(a, "POST", "/move/v1/capabilities", ctrl, "", nil); w.Code != 401 {
		t.Fatalf("无凭据 %d", w.Code)
	}
	// 管理 Cookie → 搬移数据面：拒绝（Cookie 被禁止）。
	req := httptest.NewRequest("POST", "/move/v1/capabilities", strings.NewReader(ctrl))
	req.Host = moveAddr
	req.AddCookie(cookie)
	w := httptest.NewRecorder()
	a.playbackOnly(moveAddr, nil).ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatalf("管理 Cookie 访问搬移 %d", w.Code)
	}
	// 搬移令牌 → 播放：拒绝。
	req = httptest.NewRequest("GET", "/folders", nil)
	req.Host = moveAddr
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	a.playbackOnly(moveAddr, nil).ServeHTTP(w, req)
	if w.Code != 401 {
		t.Fatalf("搬移令牌访问播放 %d", w.Code)
	}
	// 搬移令牌 → 搬移：成功。
	if w := moveCall(a, "POST", "/move/v1/capabilities", ctrl, token, nil); w.Code != 200 {
		t.Fatalf("搬移设备能力查询 %d %s", w.Code, w.Body)
	}
	// 查询串、Origin、重复 Authorization 拒绝。
	req = httptest.NewRequest("POST", "/move/v1/capabilities?x=1", strings.NewReader(ctrl))
	req.Host = moveAddr
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	a.playbackOnly(moveAddr, nil).ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatalf("查询串 %d", w.Code)
	}
	// 未知路径拒绝。
	if w := moveCall(a, "POST", "/move/v1/unknown", ctrl, token, nil); w.Code != 404 {
		t.Fatalf("未知路径 %d", w.Code)
	}
	// GET 方法拒绝（控制操作只允许 POST）。
	if w := moveCall(a, "GET", "/move/v1/capabilities", "", token, nil); w.Code != 404 {
		t.Fatalf("错误方法 %d", w.Code)
	}
	tree.VerifyOutside(t)
}

// A03/A04 + B01/B02：管理页签发绑定 → 兑换 → 能力与目录浏览；
// 响应丢失后同设备幂等，不同设备冲突。
func TestMoveEnrollAndBrowse(t *testing.T) {
	a, m, tree := moveFixture(t)
	cookie := adminLogin(t, a)
	// 准备中转绑定材料（测试地址，不连接真实中转）。
	relayDir := t.TempDir()
	creds, link, err := relay.Generate("203.0.113.7")
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := json.Marshal(remoteConfig{link, true, 10})
	if err := os.WriteFile(filepath.Join(relayDir, "remote.json"), cfg, 0600); err != nil {
		t.Fatal(err)
	}
	key, _ := json.Marshal(creds.Identity)
	if err := os.WriteFile(filepath.Join(relayDir, "remote-key.json"), key, 0600); err != nil {
		t.Fatal(err)
	}
	m.relayDir = relayDir
	// 管理页签发绑定文件。
	w := adminCall(t, a, "POST", "move-enroll", `{"alias":"公司电脑"}`, cookie)
	if w.Code != 200 {
		t.Fatalf("签发失败 %d %s", w.Code, w.Body)
	}
	if w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Header().Get("Content-Disposition"), ".lpmove") {
		t.Fatal("绑定文件头不符")
	}
	binding, err := moveproto.ParseBinding(w.Body.Bytes(), time.Now().UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if binding.RelayHost != "203.0.113.7" || binding.Alias != "公司电脑" {
		t.Fatal("绑定字段")
	}
	secret, _ := base64.StdEncoding.DecodeString(binding.Secret)
	token := randomToken()
	digest := sha256.Sum256([]byte(token))
	deviceID := randomDeviceID()
	enroll := func(reqID, dev string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{
			"protocol": 1, "requestId": reqID, "enrollment": binding.Enrollment,
			"secret":   base64.StdEncoding.EncodeToString(secret),
			"deviceId": dev, "alias": "公司电脑",
			"credentialDigest": base64.StdEncoding.EncodeToString(digest[:]),
			"clientVersion":    "test",
		})
		return moveCall(a, "POST", "/move/v1/enroll", string(body), "", nil)
	}
	if w := enroll("e1", deviceID); w.Code != 200 {
		t.Fatalf("兑换 %d %s", w.Code, w.Body)
	}
	// 响应丢失后同设备同凭据重试：返回原设备，不签发第二份。
	w2 := enroll("e2", deviceID)
	if w2.Code != 200 {
		t.Fatalf("幂等恢复 %d", w2.Code)
	}
	devices, _ := m.sink.Devices()
	if len(devices) != 1 {
		t.Fatalf("重复签发 %d", len(devices))
	}
	// 不同设备复用绑定：冲突。
	otherDigest := sha256.Sum256([]byte(randomToken()))
	body, _ := json.Marshal(map[string]any{
		"protocol": 1, "requestId": "e3", "enrollment": binding.Enrollment,
		"secret":   base64.StdEncoding.EncodeToString(secret),
		"deviceId": randomDeviceID(), "alias": "另一台",
		"credentialDigest": base64.StdEncoding.EncodeToString(otherDigest[:]),
		"clientVersion":    "test",
	})
	if w := moveCall(a, "POST", "/move/v1/enroll", string(body), "", nil); w.Code != 409 {
		t.Fatalf("第二设备 %d", w.Code)
	}
	// 能力与目录浏览。
	if err := os.MkdirAll(filepath.Join(tree.Target, "剧集", "第一季"), 0700); err != nil {
		t.Fatal(err)
	}
	w = moveCall(a, "POST", "/move/v1/capabilities", `{"protocol":1,"requestId":"c1"}`, token, nil)
	if w.Code != 200 {
		t.Fatalf("能力 %d", w.Code)
	}
	var capsResp struct {
		Code         string                `json:"code"`
		Capabilities movesink.Capabilities `json:"capabilities"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &capsResp); err != nil {
		t.Fatal(err)
	}
	if capsResp.Code != "OK" || !capsResp.Capabilities.CanCopy || !capsResp.Capabilities.CanMove {
		t.Fatalf("能力内容 %+v", capsResp.Capabilities)
	}
	rootDir := capsResp.Capabilities.RootDirID
	dirsBody, _ := json.Marshal(map[string]any{"protocol": 1, "requestId": "d1", "dirId": rootDir})
	w = moveCall(a, "POST", "/move/v1/dirs", string(dirsBody), token, nil)
	if w.Code != 200 {
		t.Fatalf("目录 %d %s", w.Code, w.Body)
	}
	var dirsResp struct {
		Page movesink.DirPage `json:"page"`
	}
	json.Unmarshal(w.Body.Bytes(), &dirsResp)
	if len(dirsResp.Page.Entries) != 1 || dirsResp.Page.Entries[0].Name != "剧集" {
		t.Fatalf("目录内容 %+v", dirsResp.Page)
	}
	// 管理状态不回显秘密。
	w = adminCall(t, a, "GET", "move-status", "", cookie)
	if w.Code != 200 || strings.Contains(w.Body.String(), base64.StdEncoding.EncodeToString(secret)) {
		t.Fatal("状态回显秘密")
	}
	tree.VerifyOutside(t)
}

// A07：撤销设备与作废兑换立即生效。
func TestMoveRevoke(t *testing.T) {
	a, m, tree := moveFixture(t)
	cookie := adminLogin(t, a)
	e, secret, _ := m.sink.CreateEnrollment("电脑", "", 10*time.Minute)
	token := randomToken()
	digest := sha256.Sum256([]byte(token))
	deviceID := randomDeviceID()
	if _, err := m.sink.Enroll(e.ID, secret, deviceID, "电脑", digest[:]); err != nil {
		t.Fatal(err)
	}
	ctrl := `{"protocol":1,"requestId":"c1"}`
	if w := moveCall(a, "POST", "/move/v1/capabilities", ctrl, token, nil); w.Code != 200 {
		t.Fatal("撤销前")
	}
	body, _ := json.Marshal(map[string]any{"device": deviceID})
	if w := adminCall(t, a, "POST", "move-revoke", string(body), cookie); w.Code != 204 {
		t.Fatalf("撤销 %d", w.Code)
	}
	w := moveCall(a, "POST", "/move/v1/capabilities", ctrl, token, nil)
	if w.Code != 401 || !strings.Contains(w.Body.String(), "REVOKED") {
		t.Fatalf("撤销后 %d %s", w.Code, w.Body)
	}
	// 作废未消费兑换。
	e2, secret2, _ := m.sink.CreateEnrollment("电脑2", "", 10*time.Minute)
	body, _ = json.Marshal(map[string]any{"enrollment": e2.ID})
	if w := adminCall(t, a, "POST", "move-revoke", string(body), cookie); w.Code != 204 {
		t.Fatal("作废兑换")
	}
	digest2 := sha256.Sum256([]byte(randomToken()))
	if _, err := m.sink.Enroll(e2.ID, secret2, randomDeviceID(), "电脑2", digest2[:]); err == nil {
		t.Fatal("已作废兑换仍可用")
	}
	tree.VerifyOutside(t)
}

// A02：管理面搬移操作需要登录、X-LitePlay 与同源。
func TestMoveAdminGuards(t *testing.T) {
	a, _, _ := moveFixture(t)
	// 未登录。
	if w := adminCall(t, a, "GET", "move-status", "", nil); w.Code != 401 {
		t.Fatalf("未登录 %d", w.Code)
	}
	cookie := adminLogin(t, a)
	// 缺 X-LitePlay。
	req := httptest.NewRequest("POST", "/admin/api/move-settings", strings.NewReader(`{}`))
	req.Host = moveAddr
	req.Header.Set("Origin", "http://"+moveAddr)
	req.AddCookie(cookie)
	w := httptest.NewRecorder()
	a.adminAPI(w, req)
	if w.Code != 403 {
		t.Fatalf("缺标记 %d", w.Code)
	}
	// 跨站 Origin（经完整入口的同源检查）。
	req = httptest.NewRequest("POST", "/admin/api/move-settings", strings.NewReader(`{}`))
	req.Host = moveAddr
	req.Header.Set("Origin", "http://evil.example")
	req.Header.Set("X-LitePlay", "1")
	req.AddCookie(cookie)
	w = httptest.NewRecorder()
	a.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatalf("跨站 %d", w.Code)
	}
	// 配置版本冲突。
	if w := adminCall(t, a, "POST", "move-settings", `{"enabled":true,"configVersion":99}`, cookie); w.Code != 409 {
		t.Fatalf("版本冲突 %d", w.Code)
	}
	// 正常启用与收窄范围。
	if w := adminCall(t, a, "POST", "move-settings", `{"enabled":true,"configVersion":0,"maxMbps":10}`, cookie); w.Code != 200 {
		t.Fatalf("设置 %d %s", w.Code, w.Body)
	}
}

// E03（部分）：搬移请求不进入播放计数与流锁。
func TestMovePlaybackIsolation(t *testing.T) {
	a, m, tree := moveFixture(t)
	meter := &remoteMeter{dir: t.TempDir(), limit: 10 << 30}
	e, secret, _ := m.sink.CreateEnrollment("电脑", "", 10*time.Minute)
	token := randomToken()
	digest := sha256.Sum256([]byte(token))
	if _, err := m.sink.Enroll(e.ID, secret, randomDeviceID(), "电脑", digest[:]); err != nil {
		t.Fatal(err)
	}
	ctrl := `{"protocol":1,"requestId":"c1"}`
	for i := 0; i < 5; i++ {
		if w := moveCall(a, "POST", "/move/v1/capabilities", ctrl, token, meter); w.Code != 200 {
			t.Fatalf("搬移 %d", w.Code)
		}
	}
	if stats := meter.window(time.Now()); stats.Requests != 0 || stats.Replaced != 0 {
		t.Fatalf("搬移污染播放计数: %+v", stats)
	}
	meter.Lock()
	used := meter.state.Used
	meter.Unlock()
	if used != 0 {
		t.Fatalf("搬移消费播放额度 %d", used)
	}
	tree.VerifyOutside(t)
}

// 范围收窄使旧目录引用与旧授权失效；换盘登记拒绝。
func TestMoveScopeChange(t *testing.T) {
	a, m, tree := moveFixture(t)
	cookie := adminLogin(t, a)
	if err := os.MkdirAll(filepath.Join(tree.Target, "Media", "内层"), 0700); err != nil {
		t.Fatal(err)
	}
	e, secret, _ := m.sink.CreateEnrollment("电脑", "", 10*time.Minute)
	token := randomToken()
	digest := sha256.Sum256([]byte(token))
	deviceID := randomDeviceID()
	if _, err := m.sink.Enroll(e.ID, secret, deviceID, "电脑", digest[:]); err != nil {
		t.Fatal(err)
	}
	rootDir := m.sink.ScopeID()
	// 收窄到 Media。
	body, _ := json.Marshal(map[string]any{"scope": "Media", "configVersion": 0})
	if w := adminCall(t, a, "POST", "move-settings", string(body), cookie); w.Code != 200 {
		t.Fatalf("收窄 %d %s", w.Code, w.Body)
	}
	// 旧授权失效（代次提升）。
	ctrl := `{"protocol":1,"requestId":"c1"}`
	if w := moveCall(a, "POST", "/move/v1/capabilities", ctrl, token, nil); w.Code != 401 {
		t.Fatalf("范围变化后旧授权 %d", w.Code)
	}
	// 重新登记设备后旧目录引用不可用。
	e2, secret2, _ := m.sink.CreateEnrollment("电脑", "", 10*time.Minute)
	token2 := randomToken()
	digest2 := sha256.Sum256([]byte(token2))
	if _, err := m.sink.Enroll(e2.ID, secret2, randomDeviceID(), "电脑", digest2[:]); err != nil {
		t.Fatal(err)
	}
	dirsBody, _ := json.Marshal(map[string]any{"protocol": 1, "requestId": "d1", "dirId": rootDir})
	if w := moveCall(a, "POST", "/move/v1/dirs", string(dirsBody), token2, nil); w.Code != 409 {
		t.Fatalf("旧目录引用 %d", w.Code)
	}
	// 新范围根可用，父级为空。
	dirsBody, _ = json.Marshal(map[string]any{"protocol": 1, "requestId": "d2", "dirId": m.sink.ScopeID()})
	w := moveCall(a, "POST", "/move/v1/dirs", string(dirsBody), token2, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "内层") {
		t.Fatalf("新范围 %d %s", w.Code, w.Body)
	}
	tree.VerifyOutside(t)
}

// E3：管理页接收队列聚合与按需展开。聚合默认不含片名与目录路径；
// 展开需要登录；未知批次与缺参被拒绝。
func TestMoveAdminBatchViews(t *testing.T) {
	a, m, tree := moveFixture(t)
	cookie := adminLogin(t, a)
	// 初始队列为空。
	w := adminCall(t, a, "GET", "move-status", "", cookie)
	if w.Code != 200 {
		t.Fatalf("状态 %d %s", w.Code, w.Body)
	}
	var st struct {
		Batches []movesink.AdminBatch `json:"batches"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Batches) != 0 {
		t.Fatalf("初始队列应为空 %+v", st.Batches)
	}
	// 登记一台搬移设备并冻结一份清单。
	e, secret, _ := m.sink.CreateEnrollment("电脑", "", 10*time.Minute)
	token := randomToken()
	digest := sha256.Sum256([]byte(token))
	deviceID := randomDeviceID()
	if _, err := m.sink.Enroll(e.ID, secret, deviceID, "电脑", digest[:]); err != nil {
		t.Fatal(err)
	}
	dirID := m.sink.ScopeID()
	data := movetest.Bytes(7, 2048)
	batchID := randomDeviceID()
	mf := moveproto.Manifest{Protocol: moveproto.Version, BatchID: batchID, VolumeID: m.sink.VolumeID(), DirID: dirID,
		Files: []moveproto.ManifestFile{{FileID: randomDeviceID(), Name: "样本.mp4", Size: int64(len(data)), SHA256: movetest.Checksum(data), Order: 0}}}
	raw, err := mf.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	mdigest, err := mf.Digest()
	if err != nil {
		t.Fatal(err)
	}
	pf, err := m.sink.Preflight(deviceID, dirID, mf.Files, "copy")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.sink.CreateBatch(deviceID, dirID, raw, mdigest, pf.PreflightID, "copy"); err != nil {
		t.Fatal(err)
	}
	// 聚合视图：有批次与设备别名，不含片名。
	w = adminCall(t, a, "GET", "move-status", "", cookie)
	if w.Code != 200 {
		t.Fatalf("状态 %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "样本.mp4") {
		t.Fatal("聚合视图不应包含片名")
	}
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Batches) != 1 {
		t.Fatalf("批次数 %d", len(st.Batches))
	}
	b := st.Batches[0]
	if b.ID != batchID || b.DeviceAlias != "电脑" || b.Files != 1 || b.TotalBytes != 2048 || b.State != moveproto.StateQueued {
		t.Fatalf("聚合内容 %+v", b)
	}
	// 展开详情：相对目录与文件进度。
	body, _ := json.Marshal(map[string]any{"batch": batchID})
	w = adminCall(t, a, "POST", "move-batch", string(body), cookie)
	if w.Code != 200 {
		t.Fatalf("详情 %d %s", w.Code, w.Body)
	}
	var det struct {
		Batch movesink.AdminBatchDetail `json:"batch"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &det); err != nil {
		t.Fatal(err)
	}
	if det.Batch.DirPath != "." || len(det.Batch.Files) != 1 || det.Batch.Files[0].Name != "样本.mp4" || det.Batch.Files[0].Size != 2048 {
		t.Fatalf("详情内容 %+v", det.Batch)
	}
	// 未知批次 404；缺参 400；未登录 401。
	unknown, _ := json.Marshal(map[string]any{"batch": randomDeviceID()})
	if w := adminCall(t, a, "POST", "move-batch", string(unknown), cookie); w.Code != 404 {
		t.Fatalf("未知批次 %d", w.Code)
	}
	if w := adminCall(t, a, "POST", "move-batch", `{}`, cookie); w.Code != 400 {
		t.Fatalf("缺参 %d", w.Code)
	}
	if w := adminCall(t, a, "POST", "move-batch", string(body), nil); w.Code != 401 {
		t.Fatalf("未登录 %d", w.Code)
	}
	tree.VerifyOutside(t)
}
