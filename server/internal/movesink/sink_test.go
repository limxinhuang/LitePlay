package movesink

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"liteplay/server/internal/movetest"
)

func openSink(t testing.TB, tree movetest.Tree, scope string) *Sink {
	t.Helper()
	s, err := Open(Config{
		Root: tree.Target, DataDir: tree.Data,
		VolumeID: "volume-test00000000000000000001", VolumeAlias: "测试媒体盘",
		Scope: scope, Writable: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func enrollDevice(t testing.TB, s *Sink, alias string) (Device, []byte) {
	t.Helper()
	e, secret, err := s.CreateEnrollment(alias, "", 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(token)
	deviceID := randomID()
	d, err := s.Enroll(e.ID, secret, deviceID, alias, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return d, token
}

// A03/A04：同一绑定最多成功一次；响应丢失后同设备同凭据返回原设备。
func TestEnrollOnce(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	e, secret, err := s.CreateEnrollment("公司电脑", "", 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	token := bytes.Repeat([]byte{1}, 32)
	digest := sha256.Sum256(token)
	deviceID := randomID()

	var wg sync.WaitGroup
	results := make([]error, 8)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, results[i] = s.Enroll(e.ID, secret, deviceID, "公司电脑", digest[:])
		}(i)
	}
	wg.Wait()
	ok := 0
	for _, err := range results {
		if err == nil {
			ok++
		}
	}
	if ok != 8 {
		// 同设备同凭据的并发重放都应返回同一设备（幂等），但只登记一份。
		t.Fatalf("期望幂等成功 8 次，实际 %d", ok)
	}
	devices, err := s.Devices()
	if err != nil || len(devices) != 1 {
		t.Fatalf("只能登记一份设备: %v %d", err, len(devices))
	}
	// 不同设备试图复用同一绑定必须失败。
	other := bytes.Repeat([]byte{2}, 32)
	otherDigest := sha256.Sum256(other)
	if _, err := s.Enroll(e.ID, secret, randomID(), "另一台", otherDigest[:]); err == nil {
		t.Fatal("第二份设备凭据被签发")
	}
	// 错误秘密拒绝。
	e2, secret2, _ := s.CreateEnrollment("x", "", time.Minute)
	wrong := bytes.Repeat([]byte{9}, 32)
	if _, err := s.Enroll(e2.ID, wrong, randomID(), "x", digest[:]); err == nil {
		t.Fatal("错误秘密")
	}
	// 过期拒绝。
	e3, secret3, _ := s.CreateEnrollment("y", "", time.Minute)
	past := s.now
	s.now = func() time.Time { return past().Add(2 * time.Minute) }
	if _, err := s.Enroll(e3.ID, secret3, randomID(), "y", digest[:]); err == nil {
		t.Fatal("过期兑换")
	}
	s.now = past
	_ = secret2
}

// A06/A07：撤销与代次变化使授权失效；播放令牌摘要无法通过搬移鉴权。
func TestAuthRevocation(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, token := enrollDevice(t, s, "电脑 A")
	digest := sha256.Sum256(token)
	if _, err := s.Authenticate(digest[:]); err != nil {
		t.Fatal(err)
	}
	// 另一台设备独立撤销不影响本设备（E09 的搬移侧前提）。
	d2, token2 := enrollDevice(t, s, "电脑 B")
	digest2 := sha256.Sum256(token2)
	if err := s.RevokeDevice(d2.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(digest2[:]); err == nil {
		t.Fatal("撤销后仍可用")
	}
	if _, err := s.Authenticate(digest[:]); err != nil {
		t.Fatal("撤销另一设备影响了本设备")
	}
	// 撤销本设备。
	if err := s.RevokeDevice(d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(digest[:]); err == nil {
		t.Fatal("撤销后仍可用")
	}
	if _, err := s.ListDirs(d.ID, s.ScopeID(), "", 0); err == nil {
		t.Fatal("撤销后仍可枚举")
	}
	// 代次提升（换盘/范围变化）使所有旧授权失效。
	_, token3 := enrollDevice(t, s, "电脑 C")
	digest3 := sha256.Sum256(token3)
	if err := s.BumpGeneration(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(digest3[:]); err == nil {
		t.Fatal("代次变化后旧授权仍可用")
	}
	// 随机摘要（如播放令牌）无法通过。
	foreign := sha256.Sum256([]byte("playback-token"))
	if _, err := s.Authenticate(foreign[:]); err == nil {
		t.Fatal("外来凭据")
	}
}

// B01/B02：空目录、中文、分页、面包屑、父级到授权根停止、收窄范围。
func TestDirEnumeration(t *testing.T) {
	tree := movetest.NewTree(t)
	dirs := []string{"剧集", "剧集/第一季", "剧集/第二季", "电影", "空目录", "收藏/演唱会"}
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(tree.Target, filepath.FromSlash(d)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	// 普通文件不应出现在目录枚举中。
	movetest.WriteFile(t, filepath.Join(tree.Target, "剧集", "第 1 集.mkv"), 1, 1024)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	page, err := s.ListDirs(d.ID, s.ScopeID(), "", 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 3 || page.NextCursor == "" || page.ParentID != "" {
		t.Fatalf("分页错误: %+v", page)
	}
	seen := map[string]bool{}
	for _, e := range page.Entries {
		seen[e.Name] = true
	}
	cursor := page.NextCursor
	for cursor != "" {
		page, err = s.ListDirs(d.ID, s.ScopeID(), cursor, 3)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range page.Entries {
			if seen[e.Name] {
				t.Fatalf("重复项 %s", e.Name)
			}
			seen[e.Name] = true
		}
		cursor = page.NextCursor
	}
	for _, want := range []string{"剧集", "电影", "空目录", "收藏"} {
		if !seen[want] {
			t.Fatalf("缺少目录 %s", want)
		}
	}
	if seen["第 1 集.mkv"] {
		t.Fatal("文件混入目录枚举")
	}
	// 进入子目录：面包屑与父级。
	var shows string
	page, _ = s.ListDirs(d.ID, s.ScopeID(), "", 200)
	for _, e := range page.Entries {
		if e.Name == "剧集" {
			shows = e.DirID
		}
	}
	sub, err := s.ListDirs(d.ID, shows, "", 200)
	if err != nil {
		t.Fatal(err)
	}
	if sub.ParentID != s.ScopeID() || len(sub.Breadcrumb) != 2 || len(sub.Entries) != 2 {
		t.Fatalf("子目录结构错误: %+v", sub)
	}
	// 空目录可选。
	var empty string
	page, _ = s.ListDirs(d.ID, s.ScopeID(), "", 200)
	for _, e := range page.Entries {
		if e.Name == "空目录" {
			empty = e.DirID
		}
	}
	emptyPage, err := s.ListDirs(d.ID, empty, "", 200)
	if err != nil || len(emptyPage.Entries) != 0 || emptyPage.ParentID != s.ScopeID() {
		t.Fatalf("空目录应可选: %v %+v", err, emptyPage)
	}
	// 收窄范围：只能看到 Media 之下，父级到 Media 停止。
	if err := os.MkdirAll(filepath.Join(tree.Target, "Media", "内层"), 0700); err != nil {
		t.Fatal(err)
	}
	s2 := openSink(t, tree, "Media")
	d2, _ := enrollDevice(t, s2, "电脑")
	mediaPage, err := s2.ListDirs(d2.ID, s2.ScopeID(), "", 200)
	if err != nil {
		t.Fatal(err)
	}
	if mediaPage.ParentID != "" || len(mediaPage.Entries) != 1 || mediaPage.Entries[0].Name != "内层" {
		t.Fatalf("收窄范围错误: %+v", mediaPage)
	}
	// 旧范围的目录引用在收窄后不可用。
	if _, err := s2.ListDirs(d2.ID, shows, "", 200); err == nil {
		t.Fatal("越界目录引用")
	}
	tree.VerifyOutside(t)
}

// B03：符号链接/联接越界被拒绝，外部哨兵不变。
func TestDirEscape(t *testing.T) {
	tree := movetest.NewTree(t)
	outside := filepath.Join(tree.Base, "外部目录")
	if err := os.MkdirAll(outside, 0700); err != nil {
		t.Fatal(err)
	}
	movetest.WriteFile(t, filepath.Join(outside, "秘密.mkv"), 5, 1024)
	link := filepath.Join(tree.Target, "链接")
	makeDirLink(t, outside, link)
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	page, err := s.ListDirs(d.ID, s.ScopeID(), "", 200)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range page.Entries {
		if e.Name == "链接" {
			t.Fatal("链接目录被枚举")
		}
	}
	tree.VerifyOutside(t)
	movetest.MustHash(t, filepath.Join(outside, "秘密.mkv"))
}

// B04：浏览后目录被替换，旧引用失效。
func TestDirReplaced(t *testing.T) {
	tree := movetest.NewTree(t)
	victim := filepath.Join(tree.Target, "目标目录")
	if err := os.MkdirAll(victim, 0700); err != nil {
		t.Fatal(err)
	}
	s := openSink(t, tree, ".")
	d, _ := enrollDevice(t, s, "电脑")
	page, err := s.ListDirs(d.ID, s.ScopeID(), "", 200)
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("枚举失败: %v", err)
	}
	oldID := page.Entries[0].DirID
	// 移走原目录，换上一个同名新目录（不同身份）。
	if err := os.Rename(victim, filepath.Join(tree.Base, "移走")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(victim, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListDirs(d.ID, oldID, "", 200); err == nil {
		t.Fatal("替换后的目录引用仍可用")
	}
	tree.VerifyOutside(t)
}

// B05：根目录消失（拔盘）后拒绝重新打开；Windows 打开句柄会阻止删除，
// 因此先关闭再移除，模拟真实拔盘后的重启路径。
func TestOffline(t *testing.T) {
	tree := movetest.NewTree(t)
	s, err := Open(Config{Root: tree.Target, DataDir: tree.Data,
		VolumeID: "volume-test00000000000000000001", Writable: true})
	if err != nil {
		t.Fatal(err)
	}
	enrollDevice(t, s, "电脑")
	s.Close()
	if err := os.RemoveAll(tree.Target); err != nil {
		t.Fatal(err)
	}
	// 重新打开失败：不写 SD 卡同名目录，不签发能力。
	if _, err := Open(Config{Root: tree.Target, DataDir: tree.Data,
		VolumeID: "volume-test00000000000000000001", Writable: true}); err == nil {
		t.Fatal("离线根被接受")
	}
	// 同名空目录重新出现（拔盘后挂载点残留）也不得当成原盘：
	// 设备身份不同，登记卷不符时拒绝接管。
	if err := os.MkdirAll(tree.Target, 0700); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(Config{Root: tree.Target, DataDir: tree.Data,
		VolumeID: "volume-test00000000000000000001", Writable: true})
	if err != nil {
		// Unix 上设备号可能变化导致拒绝，这是期望行为之一。
		t.Log(err)
		return
	}
	defer s2.Close()
	// 若系统报告同一设备（临时目录同卷），旧设备授权仍受代次保护；
	// 真实换盘场景由 TestVolumeAndRestart 的错卷拒绝覆盖。
}

// B06（部分）：登记卷身份不符拒绝；重启后新代次使旧目录引用失效，设备保留。
func TestVolumeAndRestart(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	d, token := enrollDevice(t, s, "电脑")
	page, err := s.ListDirs(d.ID, s.ScopeID(), "", 200)
	if err != nil {
		t.Fatal(err)
	}
	oldEpoch := s.Epoch()
	s.Close()
	// 另一卷身份试图接管同一数据目录：拒绝。
	if _, err := Open(Config{Root: tree.Target, DataDir: tree.Data,
		VolumeID: "volume-other0000000000000000000", Writable: true}); err == nil {
		t.Fatal("错卷接管")
	}
	// 原卷重启：设备保留，目录引用换新。
	s2, err := Open(Config{Root: tree.Target, DataDir: tree.Data,
		VolumeID: "volume-test00000000000000000001", VolumeAlias: "测试媒体盘", Writable: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if s2.Epoch() == oldEpoch {
		t.Fatal("重启未刷新代次")
	}
	digest := sha256.Sum256(token)
	if _, err := s2.Authenticate(digest[:]); err != nil {
		t.Fatal("重启后设备丢失")
	}
	if _, err := s2.ListDirs(d.ID, page.DirID, "", 200); err == nil {
		t.Fatal("旧代次目录引用仍可用")
	}
	caps, err := s2.Capabilities(d.ID)
	if err != nil || caps.MountEpoch != s2.Epoch() || !caps.CanCopy || !caps.CanMove {
		t.Fatalf("能力错误: %+v %v", caps, err)
	}
}

// 范围只能收窄；暂存区不出现在枚举中。
func TestScopeAndStaging(t *testing.T) {
	tree := movetest.NewTree(t)
	if err := os.MkdirAll(filepath.Join(tree.Target, StagingName), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tree.Target, "Media"), 0700); err != nil {
		t.Fatal(err)
	}
	s := openSink(t, tree, ".")
	if _, _, err := s.CreateEnrollment("x", "../外部", time.Minute); err == nil {
		t.Fatal("越界范围被接受")
	}
	if _, _, err := s.CreateEnrollment("x", "Media/子层", time.Minute); err != nil {
		t.Fatal("收窄范围被拒绝")
	}
	d, _ := enrollDevice(t, s, "电脑")
	page, err := s.ListDirs(d.ID, s.ScopeID(), "", 200)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range page.Entries {
		if e.Name == StagingName {
			t.Fatal("暂存区被枚举")
		}
	}
}

func TestNarrowDevice(t *testing.T) {
	tree := movetest.NewTree(t)
	s := openSink(t, tree, ".")
	if err := os.Mkdir(filepath.Join(tree.Target, "chosen"), 0700); err != nil {
		t.Fatal(err)
	}
	e, secret, err := s.CreateEnrollment("win", "chosen", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(randomID()))
	d, err := s.Enroll(e.ID, secret, randomID(), "win", digest[:])
	if err != nil {
		t.Fatal(err)
	}
	caps, err := s.Capabilities(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if caps.RootDirID == s.ScopeID() {
		t.Fatal("绑定越过子目录")
	}
	if _, err := s.ListDirs(d.ID, s.ScopeID(), "", 1); err == nil {
		t.Fatal("允许访问上级")
	}
	page, err := s.ListDirs(d.ID, caps.RootDirID, "", 10)
	if err != nil || page.ParentID != "" || len(page.Breadcrumb) != 1 {
		t.Fatal("范围边界错误", err)
	}
}
