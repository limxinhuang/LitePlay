// Package movesink 实现树莓派接收助手的核心逻辑：卷与挂载代次、
// 不可猜测目录引用、只读枚举、一次性绑定兑换、设备授权与撤销。
// 每个操作独立复核身份与范围，不信任网络层已校验的字段。
// 媒体块只落目标卷；状态库放在调用方指定的数据目录（与媒体分离）。
package movesink

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"liteplay/server/internal/moveproto"
)

// StagingName 是助手控制的暂存/保护区目录名。系统生成、不含片名、
// 不以媒体扩展名结尾。枚举、播放扫描与共享都必须排除它。
const StagingName = ".lpmove-keep"

var (
	ErrOffline       = errors.New("目标硬盘离线")
	ErrVolumeChanged = errors.New("目标卷已变化")
	ErrDirChanged    = errors.New("目录身份已变化")
	ErrDenied        = errors.New("没有权限")
	Revoked          = errors.New("授权已撤销")
	Expired          = errors.New("授权已过期")
	Conflict         = errors.New("兑换冲突")
)

func randomID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// Config 描述一次助手启动。Root 是私有可写共享根（不是公共只读媒体根）。
// VolumeID 由监督进程登记；测试可用临时注册值。Scope 是授权范围相对根的路径。
type Config struct {
	Root        string
	DataDir     string
	VolumeID    string
	VolumeAlias string
	Scope       string
	Writable    bool
	Now         func() time.Time
}

// Sink 是接收助手实例。同一数据目录同一时刻只允许一个实例。
type Sink struct {
	mu          sync.Mutex
	writeMu     sync.Mutex // 首版单写任务、单在途块；与状态锁分离，状态查询不被慢写阻塞
	rootPath    string
	root        *os.Root
	db          *sql.DB
	volumeID    string
	volumeAlias string
	epoch       string
	scopePath   string
	scopeID     string
	writable    bool
	now         func() time.Time
	// 策略由管理面设置：额度上限（0 为不限）、限速上限、播放优先探针。
	quotaLimit int64
	maxMbps    int
	busyProbe  func() bool
	mountProbe func() bool
	// 后台校验/发布任务。
	jobCtx    context.Context
	jobCancel context.CancelFunc
	sweepWake chan struct{}
	jobsWG    sync.WaitGroup
	jobs      map[string]bool // opID -> 运行中
	// 清理核验任务参数与保护副本恢复保留期。
	cleanupParams    map[string]cleanupJobParams
	protectRetention time.Duration
	// 测试故障注入与慢读模拟（生产为 nil/0）。
	readDelay         time.Duration
	faultAfterWrite   func() error
	faultBeforeRename func() error
	faultAfterRename  func() error
	faultBeforeCommit func() error
}

// Open 校验根目录、登记卷身份、分配新的 mountEpoch 并打开状态库。
// 卷设备变化时提升授权代次、清空目录引用；旧批次由上层对账，不自动接管。
func Open(cfg Config) (*Sink, error) {
	if cfg.Root == "" || cfg.DataDir == "" || cfg.VolumeID == "" {
		return nil, errors.New("缺少根目录、数据目录或卷身份")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Scope == "" {
		cfg.Scope = "."
	}
	if !allowedScope(cfg.Scope) {
		return nil, errors.New("授权范围不合法")
	}
	resolved, err := realPath(cfg.Root)
	if err != nil {
		return nil, ErrOffline
	}
	root, err := os.OpenRoot(resolved)
	if err != nil {
		return nil, ErrOffline
	}
	s := &Sink{rootPath: resolved, root: root, volumeID: cfg.VolumeID,
		volumeAlias: cfg.VolumeAlias, scopePath: filepath.ToSlash(cfg.Scope), now: cfg.Now,
		jobs: map[string]bool{}, cleanupParams: map[string]cleanupJobParams{},
		protectRetention: DefaultProtectRetention}
	s.jobCtx, s.jobCancel = context.WithCancel(context.Background())
	s.sweepWake = make(chan struct{}, 1)
	if err := os.MkdirAll(cfg.DataDir, 0700); err != nil {
		root.Close()
		return nil, err
	}
	db, err := openMoveDB(cfg.DataDir)
	if err != nil {
		root.Close()
		return nil, err
	}
	s.db = db
	if err := s.initialize(root, cfg.Writable); err != nil {
		db.Close()
		root.Close()
		return nil, err
	}
	return s, nil
}

func (s *Sink) initialize(root *os.Root, writable bool) error {
	info, err := root.Stat(".")
	if err != nil || !info.IsDir() {
		return ErrOffline
	}
	device, err := rootDevice(root)
	if err != nil || device == "" {
		return ErrOffline
	}
	// 范围路径必须真实存在且全程无链接。
	if s.scopePath != "." {
		for p := s.scopePath; p != "."; p = filepath.Dir(p) {
			li, err := root.Lstat(filepath.FromSlash(p))
			if err != nil || !li.IsDir() {
				return ErrDirChanged
			}
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	get := func(key string) string {
		var v string
		_ = tx.QueryRow(`SELECT value FROM move_meta WHERE key=?`, key).Scan(&v)
		return v
	}
	set := func(key, value string) error {
		_, err := tx.Exec(`INSERT INTO move_meta(key,value) VALUES(?,?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
		return err
	}
	if get("instance") == "" {
		if err := set("instance", randomID()); err != nil {
			return err
		}
	}
	registeredVolume := get("volume_id")
	if registeredVolume != "" && registeredVolume != s.volumeID {
		return ErrVolumeChanged
	}
	generation := get("generation")
	if generation == "" {
		generation = "1"
	}
	if old := get("volume_device"); old != "" && (old != device || get("scope_path") != s.scopePath) {
		// 同名挂载点换了盘：提升代次使旧授权与目录引用全部失效。
		generation = bump(generation)
		if _, err := tx.Exec("DELETE FROM move_enrollments WHERE consumed=0"); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM move_dirs`); err != nil {
			return err
		}
	}
	s.epoch = randomID()
	for key, value := range map[string]string{
		"volume_id": s.volumeID, "volume_alias": s.volumeAlias,
		"volume_device": device, "epoch": s.epoch, "generation": generation,
		"scope_path": s.scopePath,
	} {
		if err := set(key, value); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM move_dirs WHERE epoch<>?`, s.epoch); err != nil {
		return err
	}
	scopeID, err := s.issueDirTx(tx, s.scopePath)
	if err != nil {
		return err
	}
	s.scopeID = scopeID
	if err := tx.Commit(); err != nil {
		return err
	}
	s.writable = writable && s.probeWritable()
	if err := s.ensureStaging(); err != nil {
		if errors.Is(err, ErrStaging) {
			s.writable = false
			return nil
		}
		return err
	}
	if err := s.recoverBatches(); err != nil {
		return err
	}
	return nil
}

// ensureStaging 确认暂存/保护区归属。用户已有同名目录不得被接管：
// 缺少本实例标记时禁用写入，而不是覆盖或清空。
func (s *Sink) ensureStaging() error {
	marker := filepath.Join(StagingName, "owner.json")
	info, err := s.root.Lstat(StagingName)
	if err == nil {
		if !info.IsDir() || !s.ownsStaging() {
			return ErrStaging
		}
		return nil
	}
	if !os.IsNotExist(err) {
		return err
	}
	if !s.writable {
		return nil
	}
	if err := s.root.Mkdir(StagingName, 0700); err != nil {
		return err
	}
	f, err := s.root.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err = json.NewEncoder(f).Encode(map[string]string{"instance": s.meta("instance"), "volume": s.volumeID}); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	return syncDir(filepath.Join(s.rootPath, StagingName))
}

// 清理时只能核对现有标记，不得生成新标记来认领已有内容。
func (s *Sink) ownsStaging() bool {
	dir, err := s.root.Lstat(StagingName)
	if err != nil || !dir.IsDir() {
		return false
	}
	marker := filepath.Join(StagingName, "owner.json")
	mi, err := s.root.Lstat(marker)
	if err != nil || !mi.Mode().IsRegular() || mi.Size() > 1024 || s.nlink(marker) != 1 {
		return false
	}
	raw, err := s.root.ReadFile(marker)
	var own struct{ Instance, Volume string }
	return err == nil && json.Unmarshal(raw, &own) == nil && own.Instance != "" &&
		own.Instance == s.meta("instance") && own.Volume == s.volumeID
}

func bump(generation string) string {
	var n int64
	fmt.Sscanf(generation, "%d", &n)
	return fmt.Sprintf("%d", n+1)
}

// probeWritable 用一次受控新建+删除确认真实可写，不依赖配置声明。
func (s *Sink) probeWritable() bool {
	f, err := os.CreateTemp(s.rootPath, ".lpmove-probe-")
	if err != nil {
		return false
	}
	name := f.Name()
	f.Close()
	return os.Remove(name) == nil
}

// Close 停止后台任务，释放目录句柄与状态库。
func (s *Sink) Close() error {
	s.jobCancel()
	s.jobsWG.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.db.Close()
	if e := s.root.Close(); err == nil {
		err = e
	}
	return err
}

// SetPolicy 更新管理面策略。额度单位字节（0 为不限），限速单位 Mbps。
func (s *Sink) SetPolicy(quotaBytes int64, maxMbps int, busy func() bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.quotaLimit = quotaBytes
	s.maxMbps = maxMbps
	s.busyProbe = busy
}

// QuotaOverview 返回当月搬移账本（管理面展示）。
func (s *Sink) QuotaOverview() (month string, used, reserved, limit int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	month = monthKey(s.now())
	_ = s.db.QueryRow(`SELECT used,reserved FROM move_quota WHERE month=?`, month).Scan(&used, &reserved)
	return month, used, reserved, s.quotaLimit
}

func (s *Sink) meta(key string) string {
	var v string
	_ = s.db.QueryRow(`SELECT value FROM move_meta WHERE key=?`, key).Scan(&v)
	return v
}

// Instance 返回家庭实例随机标识（绑定文件使用）。
func (s *Sink) Instance() string { return s.meta("instance") }

// Epoch 返回本次挂载代次。
func (s *Sink) Epoch() string { return s.meta("epoch") }

// VolumeID 返回登记的卷身份。
func (s *Sink) VolumeID() string { return s.volumeID }

// ScopeID 返回授权根的目录引用。
func (s *Sink) ScopeID() string { s.mu.Lock(); defer s.mu.Unlock(); return s.scopeID }

// Writable 报告实测可写性。
func (s *Sink) Writable() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.writable }

// issueDirTx 为相对路径签发或复用目录引用，绑定文件身份与代次。
func (s *Sink) issueDirTx(tx *sql.Tx, path string) (string, error) {
	identity, err := s.dirIdentity(path)
	if err != nil {
		return "", err
	}
	var id string
	err = tx.QueryRow(`SELECT id FROM move_dirs WHERE path=? AND epoch=? AND identity=?`,
		path, s.epoch, identity).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	id = randomID()
	if _, err := tx.Exec(`INSERT INTO move_dirs(id,path,identity,epoch,created) VALUES(?,?,?,?,?)`,
		id, path, identity, s.epoch, s.now().UnixMilli()); err != nil {
		return "", err
	}
	return id, nil
}

// dirIdentity 打开目录句柄并返回设备+文件身份。拒绝链接与特殊文件。
func (s *Sink) dirIdentity(path string) (string, error) {
	for p := path; p != "."; p = filepath.Dir(p) {
		li, err := s.root.Lstat(filepath.FromSlash(p))
		if err != nil || !li.IsDir() {
			return "", ErrDirChanged
		}
	}
	f, err := s.root.Open(filepath.FromSlash(path))
	if err != nil {
		return "", ErrOffline
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.IsDir() {
		return "", ErrDirChanged
	}
	base, err := s.root.Stat(".")
	if err != nil || !sameDevice(base, info) {
		return "", ErrVolumeChanged
	}
	key, err := fileKey(f, info)
	if err != nil {
		return "", err
	}
	device, err := rootDevice(s.root)
	if err != nil {
		return "", err
	}
	return device + ":" + key, nil
}

// resolveDir 反查目录引用并复核身份。任何变化都使引用失效。
func (s *Sink) resolveDir(dirID string) (string, error) {
	var path, identity, epoch string
	err := s.db.QueryRow(`SELECT path,identity,epoch FROM move_dirs WHERE id=?`, dirID).Scan(&path, &identity, &epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrDirChanged
	}
	if err != nil {
		return "", err
	}
	if epoch != s.epoch {
		return "", ErrDirChanged
	}
	if !allowedScope(path) || (s.scopePath != "." && path != s.scopePath && !strings.HasPrefix(path, s.scopePath+"/")) {
		return "", ErrDenied
	}
	current, err := s.dirIdentity(path)
	if err != nil {
		return "", err
	}
	if current != identity {
		return "", ErrDirChanged
	}
	return path, nil
}

// Crumb 是面包屑中的一级。
type Crumb = moveproto.Crumb

// DirEntry 是一个可选子目录。空目录同样返回。
type DirEntry = moveproto.DirEntry

// DirPage 是目录枚举结果。游标绑定目录版本，刷新后旧游标失效。
type DirPage = moveproto.DirPage

// ListDirs 枚举授权范围内的子目录。deviceID 必须已通过授权且范围匹配。
// 拒绝符号链接、跨设备、系统目录与暂存区；父级到授权根即停止。
func (s *Sink) ListDirs(deviceID, dirID, cursor string, limit int) (DirPage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var page DirPage
	if err := s.checkDevice(deviceID); err != nil {
		return page, err
	}
	if limit <= 0 || limit > moveproto.MaxDirPage {
		limit = moveproto.MaxDirPage
	}
	scope, err := s.deviceScope(deviceID)
	if err != nil {
		return page, err
	}
	path, err := s.deviceDir(deviceID, dirID)
	if err != nil {
		return page, err
	}
	dir, err := s.root.Open(filepath.FromSlash(path))
	if err != nil {
		return page, ErrOffline
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil {
		return page, ErrOffline
	}
	version, err := fileKey(dir, info)
	if err != nil {
		return page, err
	}
	version = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s|%d", version, info.ModTime().UnixNano()))))
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return page, ErrOffline
	}
	base, err := s.root.Stat(".")
	if err != nil {
		return page, ErrOffline
	}
	names := []string{}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || systemFolder(name) || strings.EqualFold(name, StagingName) {
			continue
		}
		rel := filepath.Join(filepath.FromSlash(path), name)
		li, err := s.root.Lstat(rel)
		if err != nil || !li.IsDir() || !sameDevice(base, li) {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	// 游标校验：版本不符说明目录已刷新，旧游标作废。
	after := ""
	if cursor != "" {
		parts := strings.SplitN(cursor, ":", 2)
		if len(parts) != 2 || parts[0] != version {
			return page, ErrDirChanged
		}
		after = parts[1]
	}
	tx, err := s.db.Begin()
	if err != nil {
		return page, err
	}
	defer tx.Rollback()
	page = DirPage{DirID: dirID, Epoch: s.epoch, VolumeID: s.volumeID, Breadcrumb: []Crumb{}}
	if path != scope {
		parent := filepath.Dir(path)
		parentID, err := s.issueDirTx(tx, filepath.ToSlash(parent))
		if err != nil {
			return page, err
		}
		page.ParentID = parentID
	}
	for p := path; ; p = filepath.Dir(p) {
		rel := filepath.ToSlash(p)
		id, err := s.issueDirTx(tx, rel)
		if err != nil {
			return page, err
		}
		name := filepath.Base(filepath.FromSlash(rel))
		if rel == scope {
			name = s.volumeAlias
			if name == "" {
				name = "媒体盘"
			}
		}
		page.Breadcrumb = append([]Crumb{{DirID: id, Name: name}}, page.Breadcrumb...)
		if rel == scope || p == "." {
			break
		}
	}
	count := 0
	last := ""
	for _, name := range names {
		if after != "" && name <= after {
			continue
		}
		if count == limit {
			page.NextCursor = version + ":" + last
			break
		}
		rel := filepath.ToSlash(filepath.Join(filepath.FromSlash(path), name))
		id, err := s.issueDirTx(tx, rel)
		if err != nil {
			return page, err
		}
		page.Entries = append(page.Entries, DirEntry{DirID: id, Name: name})
		count++
		last = name
	}
	if err := tx.Commit(); err != nil {
		return page, err
	}
	return page, nil
}

// systemFolder 与播放侧保持一致的回收站/系统元数据排除。
func systemFolder(name string) bool {
	switch strings.ToLower(name) {
	case "$recycle.bin", "system volume information", "recycler", ".trashes", ".trash", ".spotlight-v100", ".fseventsd", "lost+found":
		return true
	}
	return strings.HasPrefix(strings.ToLower(name), ".trash-")
}

// Limits 公布实际资源限制。
type Limits = moveproto.Limits

// Capabilities 是能力响应。CanMove=writable（暂存归属已在 Open 时验证）；
// 实际删除由引擎侧整批闸门逐批把关。
type Capabilities = moveproto.Capabilities

// Capabilities 复核设备授权后返回当前卷能力。
func (s *Sink) Capabilities(deviceID string) (Capabilities, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c Capabilities
	if err := s.checkDevice(deviceID); err != nil {
		return c, err
	}
	scope, err := s.deviceScope(deviceID)
	if err != nil {
		return c, err
	}
	c = s.capabilitiesLocked()
	if scope != s.scopePath {
		tx, err := s.db.Begin()
		if err != nil {
			return c, err
		}
		defer tx.Rollback()
		id, err := s.issueDirTx(tx, scope)
		if err != nil {
			return c, err
		}
		if err = tx.Commit(); err != nil {
			return c, err
		}
		c.RootDirID = id
		c.ScopeID = id
	}
	return c, nil
}

func (s *Sink) capabilitiesLocked() Capabilities {
	free, err := freeSpace(s.rootPath)
	if err != nil {
		free = 0
	}
	return Capabilities{
		VolumeAlias: s.volumeAlias, VolumeID: s.volumeID, MountEpoch: s.epoch,
		ScopeID: s.scopeID, RootDirID: s.scopeID, FreeBytes: free,
		Writable: s.writable, CanCopy: s.writable, CanMove: s.writable, MaxMbps: s.maxMbps,
		Limits: Limits{MaxBatchFiles: moveproto.MaxBatchFiles, MaxDirPage: moveproto.MaxDirPage,
			// ChunkBytes 是可接受块上限；建议默认值仍为 DefaultChunk（512 KiB），
			// 发送端默认用建议值，大文件可显式协商到上限以摊薄每块持久化开销。
			MaxNameBytes: moveproto.MaxNameBytes, ChunkBytes: moveproto.MaxChunk, MinChunkBytes: moveproto.MinChunk},
		Formats: moveproto.VideoExtensions,
	}
}

// Overview 是管理面状态（无需设备授权，不暴露目录内容）。
func (s *Sink) Overview() Capabilities {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.capabilitiesLocked()
}

// UpdateScope 收窄或调整授权范围。范围变化提升代次，使旧授权与
// 目录引用失效；旧任务不得悄悄写进新范围。
func (s *Sink) UpdateScope(scope string) error { return s.ChangeScope(scope, nil) }
func allowedScope(scope string) bool {
	if !filepath.IsLocal(scope) || filepath.ToSlash(filepath.Clean(scope)) != filepath.ToSlash(scope) {
		return false
	}
	for _, part := range strings.Split(filepath.ToSlash(scope), "/") {
		if strings.EqualFold(part, StagingName) {
			return false
		}
	}
	return true
}

// 保存失败不提交目录和代次变化。重启时根据持久化范围重新核对代次。
func (s *Sink) ChangeScope(scope string, persist func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if scope == "" {
		scope = "."
	}
	if !allowedScope(scope) {
		return ErrDenied
	}
	scope = filepath.ToSlash(scope)
	if scope != "." {
		for p := scope; p != "."; p = filepath.Dir(p) {
			li, err := s.root.Lstat(filepath.FromSlash(p))
			if err != nil || !li.IsDir() {
				return ErrDirChanged
			}
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current string
	if err := tx.QueryRow(`SELECT value FROM move_meta WHERE key='generation'`).Scan(&current); err != nil {
		return err
	}
	g := bump(current)
	if _, err := tx.Exec("DELETE FROM move_enrollments WHERE consumed=0"); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO move_meta(key,value) VALUES('generation',?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, g); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM move_dirs`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO move_meta(key,value) VALUES('scope_path',?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, scope); err != nil {
		return err
	}
	id, err := s.issueDirTx(tx, scope)
	if err != nil {
		return err
	}
	if persist != nil {
		if err := persist(); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		s.writable = false
		return err
	}
	s.scopePath = scope
	s.scopeID = id
	return nil
}

func (s *Sink) SetMountProbe(fn func() bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mountProbe = fn
}
