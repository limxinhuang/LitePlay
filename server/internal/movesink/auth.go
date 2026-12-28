package movesink

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	"liteplay/server/internal/moveproto"
)

// Device 是已登记的搬移设备。长期秘密只保存在 Windows 受保护存储，
// 这里只有不可逆摘要。
type Device = moveproto.Device

// Enrollment 是一次性绑定材料的登记记录（不含明文秘密）。
type Enrollment struct {
	ID       string `json:"id"`
	Alias    string `json:"alias"`
	Scope    string `json:"scope"`
	Expires  int64  `json:"expires"`
	Consumed bool   `json:"consumed"`
	DeviceID string `json:"deviceId,omitempty"`
}

// CreateEnrollment 生成一次性兑换材料。秘密由系统安全随机源产生 32 字节，
// 只返回给调用方一次；库里只存摘要。scope 只能收窄，不能超出当前授权范围。
func (s *Sink) CreateEnrollment(alias, scope string, ttl time.Duration) (Enrollment, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var e Enrollment
	if ttl <= 0 || ttl > 10*time.Minute {
		ttl = 10 * time.Minute
	}
	if scope == "" {
		scope = s.scopePath
	}
	if !allowedScope(scope) || !withinScope(s.scopePath, scope) {
		return e, nil, ErrDenied
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return e, nil, err
	}
	e = Enrollment{ID: randomID(), Alias: alias, Scope: scope,
		Expires: s.now().Add(ttl).UnixMilli()}
	digest := sha256.Sum256(secret)
	if _, err := s.db.Exec(`INSERT INTO move_enrollments(id,digest,alias,scope,expires,consumed) VALUES(?,?,?,?,?,0)`,
		e.ID, digest[:], e.Alias, e.Scope, e.Expires); err != nil {
		return e, nil, err
	}
	return e, secret, nil
}

func withinScope(parent, child string) bool {
	if parent == "." {
		return child == "." || isLocalRel(child)
	}
	return child == parent || (isLocalRel(child) && len(child) > len(parent) && child[:len(parent)] == parent && child[len(parent)] == '/')
}

func isLocalRel(p string) bool {
	if p == "" || p == "." {
		return p == "."
	}
	for _, seg := range splitPath(p) {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func splitPath(p string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(p); i++ {
		if i == len(p) || p[i] == '/' {
			out = append(out, p[start:i])
			start = i + 1
		}
	}
	return out
}

// Enroll 在一个事务内验证并消费兑换权。同一绑定最多成功一次；
// 响应丢失后同一设备用同一凭据摘要重试返回原设备，不签发第二份。
func (s *Sink) Enroll(enrollmentID string, secret []byte, deviceID, alias string, tokenDigest []byte) (Device, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var d Device
	if !validID(enrollmentID) || !validID(deviceID) || len(secret) != 32 || len(tokenDigest) != 32 {
		return d, errors.New("兑换参数不合法")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return d, err
	}
	defer tx.Rollback()
	var storedDigest []byte
	var expires int64
	var consumed int
	var consumedDevice, scope string
	err = tx.QueryRow(`SELECT digest,expires,consumed,coalesce(device_id,''),scope FROM move_enrollments WHERE id=?`,
		enrollmentID).Scan(&storedDigest, &expires, &consumed, &consumedDevice, &scope)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrDenied
	}
	if err != nil {
		return d, err
	}
	sum := sha256.Sum256(secret)
	if subtle.ConstantTimeCompare(sum[:], storedDigest) != 1 {
		return d, ErrDenied
	}
	if s.now().UnixMilli() >= expires {
		return d, Expired
	}
	if !allowedScope(scope) || !withinScope(s.scopePath, scope) {
		return d, ErrDenied
	}
	if consumed != 0 {
		if consumedDevice != deviceID {
			return d, Conflict
		}
		err = tx.QueryRow(`SELECT id,alias,generation,scope,enrolled_at,coalesce(revoked_at,0),last_seen
			FROM move_devices WHERE id=? AND digest=?`, deviceID, tokenDigest).
			Scan(&d.ID, &d.Alias, &d.Generation, &d.Scope, &d.EnrolledAt, &d.RevokedAt, &d.LastSeen)
		if err != nil {
			return d, Conflict
		}
		return d, tx.Commit()
	}
	var generation int64
	if err := tx.QueryRow(`SELECT cast(value AS INTEGER) FROM move_meta WHERE key='generation'`).Scan(&generation); err != nil {
		return d, err
	}
	now := s.now().UnixMilli()
	if _, err := tx.Exec(`UPDATE move_enrollments SET consumed=1, device_id=? WHERE id=? AND consumed=0`,
		deviceID, enrollmentID); err != nil {
		return d, err
	}
	if _, err := tx.Exec(`INSERT INTO move_devices(id,alias,digest,generation,scope,enrolled_at,last_seen) VALUES(?,?,?,?,?,?,?)`,
		deviceID, alias, tokenDigest, generation, scope, now, now); err != nil {
		return d, err
	}
	d = Device{ID: deviceID, Alias: alias, Generation: generation, Scope: scope, EnrolledAt: now, LastSeen: now}
	return d, tx.Commit()
}

// Authenticate 按摘要反查设备。撤销或代次变化立即失效。
// 恒定时间比较由唯一摘要索引完成，不向调用方回显秘密。
func (s *Sink) Authenticate(tokenDigest []byte) (Device, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var d Device
	if len(tokenDigest) != 32 {
		return d, ErrDenied
	}
	err := s.db.QueryRow(`SELECT id,alias,generation,scope,enrolled_at,coalesce(revoked_at,0),last_seen
		FROM move_devices WHERE digest=?`, tokenDigest).
		Scan(&d.ID, &d.Alias, &d.Generation, &d.Scope, &d.EnrolledAt, &d.RevokedAt, &d.LastSeen)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrDenied
	}
	if err != nil {
		return d, err
	}
	if d.RevokedAt != 0 {
		return d, Revoked
	}
	if d.Generation != s.generation() {
		return d, Revoked
	}
	_, _ = s.db.Exec(`UPDATE move_devices SET last_seen=? WHERE id=?`, s.now().UnixMilli(), d.ID)
	d.LastSeen = s.now().UnixMilli()
	return d, nil
}

func (s *Sink) generation() int64 {
	var g int64
	_ = s.db.QueryRow(`SELECT cast(value AS INTEGER) FROM move_meta WHERE key='generation'`).Scan(&g)
	return g
}

// checkDevice 是助手侧的独立复核：设备存在、未撤销、代次一致。
func (s *Sink) checkDevice(deviceID string) error {
	if s.mountProbe != nil && !s.mountProbe() {
		return ErrVolumeChanged
	}
	if !validID(deviceID) {
		return ErrDenied
	}
	var revoked int64
	var generation int64
	err := s.db.QueryRow(`SELECT coalesce(revoked_at,0),generation FROM move_devices WHERE id=?`, deviceID).Scan(&revoked, &generation)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDenied
	}
	if err != nil {
		return err
	}
	if revoked != 0 || generation != s.generation() {
		return Revoked
	}
	return nil
}

// RevokeDevice 撤销单个设备：拒绝新请求、禁止新清理许可。
// 已提交的目标文件保持不变。
func (s *Sink) RevokeDevice(deviceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE move_devices SET revoked_at=? WHERE id=? AND revoked_at IS NULL`,
		s.now().UnixMilli(), deviceID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		return ErrDenied
	}
	return nil
}

// BumpGeneration 在范围变化、换盘、证书变化时使全部旧授权与目录引用失效。
func (s *Sink) BumpGeneration() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := bump(s.meta("generation"))
	if _, err := s.db.Exec(`INSERT INTO move_meta(key,value) VALUES('generation',?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, g); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM move_dirs`)
	return err
}

// RevokeEnrollment 作废未消费的兑换材料。
func (s *Sink) RevokeEnrollment(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE move_enrollments SET expires=0 WHERE id=? AND consumed=0 AND expires>0`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		return ErrDenied
	}
	return nil
}

// Devices 返回设备摘要（不含凭据）。
func (s *Sink) Devices() ([]Device, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT id,alias,generation,scope,enrolled_at,coalesce(revoked_at,0),last_seen
		FROM move_devices ORDER BY enrolled_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Device{}
	for rows.Next() {
		var d Device
		if err := rows.Scan(&d.ID, &d.Alias, &d.Generation, &d.Scope, &d.EnrolledAt, &d.RevokedAt, &d.LastSeen); err != nil {
			return nil, err
		}
		list = append(list, d)
	}
	return list, rows.Err()
}

// Enrollments 返回未消费兑换的摘要（不含秘密）。
func (s *Sink) Enrollments() ([]Enrollment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT id,alias,scope,expires,consumed,coalesce(device_id,'') FROM move_enrollments ORDER BY expires`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Enrollment{}
	for rows.Next() {
		var e Enrollment
		var consumed int
		if err := rows.Scan(&e.ID, &e.Alias, &e.Scope, &e.Expires, &consumed, &e.DeviceID); err != nil {
			return nil, err
		}
		e.Consumed = consumed != 0
		list = append(list, e)
	}
	return list, rows.Err()
}

func validID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func (s *Sink) deviceScope(deviceID string) (string, error) {
	var scope string
	if err := s.db.QueryRow("SELECT scope FROM move_devices WHERE id=?", deviceID).Scan(&scope); err != nil {
		return "", err
	}
	if !allowedScope(scope) || !withinScope(s.scopePath, scope) {
		return "", ErrDenied
	}
	return scope, nil
}
func (s *Sink) deviceDir(deviceID, dirID string) (string, error) {
	scope, err := s.deviceScope(deviceID)
	if err != nil {
		return "", err
	}
	path, err := s.resolveDir(dirID)
	if err != nil {
		return "", err
	}
	if !withinScope(scope, path) {
		return "", ErrDenied
	}
	return path, nil
}

// BindRelay 只接收两张公开证书的组合摘要。换绑、换证及退回旧中转均清除旧授权。
// 2001 没有记录中转身份，首次升级同样要求重新兑换。
func (s *Sink) BindRelay(key string) error {
	if raw, err := hex.DecodeString(key); err != nil || len(raw) != sha256.Size {
		return ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var previous string
	err = tx.QueryRow("SELECT value FROM move_meta WHERE key='relay_identity'").Scan(&previous)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if previous == key {
		return nil
	}
	if _, err = tx.Exec("UPDATE move_devices SET revoked_at=? WHERE revoked_at IS NULL", s.now().UnixMilli()); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM move_enrollments"); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM move_dirs"); err != nil {
		return err
	}
	id, err := s.issueDirTx(tx, s.scopePath)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT OR REPLACE INTO move_meta(key,value) VALUES('relay_identity',?)", key); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.scopeID = id
	return nil
}
