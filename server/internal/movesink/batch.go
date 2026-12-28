package movesink

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"liteplay/server/internal/moveproto"
)

// 阶段 C 的业务错误。网络层映射为协议错误码；助手不持有源删除路径。
var (
	ErrInvalid      = errors.New("请求参数不合法")
	ErrQuota        = errors.New("本月搬移额度不足")
	ErrNoSpace      = errors.New("目标空间不足")
	ErrNameConflict = errors.New("目标存在同名文件")
	ErrManifest     = errors.New("清单与登记不一致")
	ErrOffset       = errors.New("偏移与已确认进度冲突")
	ErrHash         = errors.New("内容校验不一致")
	ErrSync         = errors.New("持久化失败")
	ErrPlayback     = errors.New("播放优先")
	ErrNotFound     = errors.New("批次不存在")
	ErrState        = errors.New("当前状态不允许该操作")
	ErrStaging      = errors.New("暂存区归属不能确认")
)

// StagingRetention 是半成品续传保留期。过期先标为待确认，
// 由管理员主动清理已验证归属的未提交暂存。
const StagingRetention = 7 * 24 * time.Hour

// 暂存与保护路径（相对授权根）。系统生成、不含片名、无媒体扩展名。
func stagingRel(batchID, fileID string) string {
	return filepath.ToSlash(filepath.Join(StagingName, "b", batchID, fileID))
}
func protectRel(batchID, fileID string) string {
	return filepath.ToSlash(filepath.Join(StagingName, "p", batchID, fileID))
}
func batchDirRel(batchID string) string {
	return filepath.ToSlash(filepath.Join(StagingName, "b", batchID))
}
func protectDirRel(batchID string) string {
	return filepath.ToSlash(filepath.Join(StagingName, "p", batchID))
}

// margin 是空间安全余量：2 GiB 与卷容量 2% 的较大值。
func margin(total int64) int64 {
	const twoGiB = 2 << 30
	if m := total / 50; m > twoGiB {
		return m
	}
	return twoGiB
}

type batchRow struct {
	ID         string
	DeviceID   string
	Generation int64
	VolumeID   string
	DirID      string
	DirPath    string
	DirIdent   string
	Epoch      string
	Manifest   []byte
	Digest     string
	Mode       string
	State      string
	Revision   int64
	Reserved   int64
	Cancel     int
	PauseUser  int
	Error      string
	Created    int64
	Updated    int64
}

func scanBatch(row interface{ Scan(...any) error }) (batchRow, error) {
	var b batchRow
	err := row.Scan(&b.ID, &b.DeviceID, &b.Generation, &b.VolumeID, &b.DirID, &b.DirPath, &b.DirIdent,
		&b.Epoch, &b.Manifest, &b.Digest, &b.Mode, &b.State, &b.Revision, &b.Reserved,
		&b.Cancel, &b.PauseUser, &b.Error, &b.Created, &b.Updated)
	return b, err
}

const batchCols = `id,device_id,generation,volume_id,dir_id,dir_path,dir_identity,epoch,manifest,digest,mode,state,revision,reserved,cancel_intent,pause_user,error,created,updated`

func (s *Sink) loadBatchTx(tx *sql.Tx, id string) (batchRow, error) {
	return scanBatch(tx.QueryRow(`SELECT `+batchCols+` FROM move_batches WHERE id=?`, id))
}

func (s *Sink) loadBatch(id string) (batchRow, error) {
	return scanBatch(s.db.QueryRow(`SELECT `+batchCols+` FROM move_batches WHERE id=?`, id))
}

func bumpRevisionTx(tx *sql.Tx, id string, now int64) error {
	_, err := tx.Exec(`UPDATE move_batches SET revision=revision+1, updated=? WHERE id=?`, now, id)
	return err
}

func (s *Sink) setBatchStateTx(tx *sql.Tx, id, state, errMsg string, now int64) error {
	_, err := tx.Exec(`UPDATE move_batches SET state=?, error=?, updated=? WHERE id=?`, state, errMsg, now, id)
	if err != nil {
		return err
	}
	return bumpRevisionTx(tx, id, now)
}

// activeReservedTx 汇总其他活跃批次的预留量。
func activeReservedTx(q interface{ QueryRow(string, ...any) *sql.Row }, exclude string) (int64, error) {
	var sum sql.NullInt64
	err := q.QueryRow(`SELECT sum(reserved) FROM move_batches WHERE id<>? AND state IN (?,?,?,?,?)`,
		exclude, moveproto.StateQueued, moveproto.StateTransferring, moveproto.StatePaused,
		moveproto.StateVerifying, moveproto.StatePublishing).Scan(&sum)
	if err != nil {
		return 0, err
	}
	return sum.Int64, nil
}

// nameConflicts 用保守大小写折叠检查目标目录已有名称。
func (s *Sink) nameConflicts(dirPath string, names []string) ([]string, error) {
	dir, err := s.root.Open(filepath.FromSlash(dirPath))
	if err != nil {
		return nil, ErrOffline
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, ErrOffline
	}
	existing := map[string]bool{}
	for _, e := range entries {
		existing[moveproto.FoldName(e.Name())] = true
	}
	conflicts := []string{}
	for _, n := range names {
		if existing[moveproto.FoldName(n)] {
			conflicts = append(conflicts, n)
		}
	}
	return conflicts, nil
}

// Preflight 是只读预检：同名冲突、空间与额度预估。无写入副作用。
func (s *Sink) Preflight(deviceID, dirID string, files []moveproto.ManifestFile, mode string) (moveproto.Preflight, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var p moveproto.Preflight
	if err := s.checkDevice(deviceID); err != nil {
		return p, err
	}
	if mode != "copy" && mode != "move" {
		return p, ErrInvalid
	}
	if !s.writable {
		return p, ErrStaging
	}
	path, err := s.deviceDir(deviceID, dirID)
	if err != nil {
		return p, err
	}
	if len(files) == 0 || len(files) > moveproto.MaxBatchFiles {
		return p, ErrInvalid
	}
	var total int64
	seen := map[string]bool{}
	names := []string{}
	for i, f := range files {
		if f.Order != i || !moveproto.ValidName(f.Name) || !moveproto.IsVideoName(f.Name) || f.Size <= 0 || f.Size > 1<<62 {
			return p, ErrInvalid
		}
		key := moveproto.FoldName(f.Name)
		if seen[key] {
			return p, ErrNameConflict
		}
		seen[key] = true
		names = append(names, f.Name)
		total += f.Size
	}
	conflicts, err := s.nameConflicts(path, names)
	if err != nil {
		return p, err
	}
	digest, err := moveproto.PreflightDigest(dirID, files)
	if err != nil {
		return p, err
	}
	free, totalCap, err := volumeSpace(s.rootPath)
	if err != nil {
		return p, ErrOffline
	}
	other, err := activeReservedTx(s.db, "")
	if err != nil {
		return p, err
	}
	estimate := 2 * total // 暂存 + 保护副本
	now := s.now()
	p = moveproto.Preflight{
		PreflightID: randomID(), Expires: now.Add(10 * time.Minute).UnixMilli(),
		EstimateBytes: estimate, Conflicts: conflicts, FreeBytes: free,
	}
	if s.quotaLimit > 0 {
		var used, reserved int64
		month := monthKey(now)
		if err := s.db.QueryRow(`SELECT used,reserved FROM move_quota WHERE month=?`, month).Scan(&used, &reserved); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return p, err
		}
		p.QuotaRemaining = s.quotaLimit - used - reserved
		if p.QuotaRemaining < 0 {
			p.QuotaRemaining = 0
		}
	} else {
		p.QuotaRemaining = -1 // 不限额
	}
	if len(conflicts) > 0 {
		return p, ErrNameConflict
	}
	if free < other+estimate+margin(totalCap) {
		return p, ErrNoSpace
	}
	if s.quotaLimit > 0 && p.QuotaRemaining < total {
		return p, ErrQuota
	}
	if _, err := s.db.Exec(`INSERT INTO move_preflight(id,device_id,dir_id,digest,expires,estimate,mode) VALUES(?,?,?,?,?,?,?)`,
		p.PreflightID, deviceID, dirID, digest, p.Expires, estimate, mode); err != nil {
		return p, err
	}
	return p, nil
}

// CreateBatch 冻结清单并预留空间。仅同批同摘要同模式可重放；
// 预检版本、目录身份、名称冲突、空间与额度在提交时再次复核。
// 模式变更必须新建批次，旧授权不覆盖新清单（D04）。
func (s *Sink) CreateBatch(deviceID, dirID string, raw []byte, digest, preflightID, mode string) (moveproto.BatchStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var st moveproto.BatchStatus
	if err := s.checkDevice(deviceID); err != nil {
		return st, err
	}
	if mode != "copy" && mode != "move" {
		return st, ErrInvalid
	}
	if !s.writable {
		return st, ErrStaging
	}
	m, err := moveproto.ParseManifest(raw)
	if err != nil {
		return st, err
	}
	if moveproto.DigestBytes(raw) != digest {
		return st, ErrManifest
	}
	if m.VolumeID != s.volumeID || m.DirID != dirID {
		return st, ErrManifest
	}
	path, err := s.deviceDir(deviceID, dirID)
	if err != nil {
		return st, err
	}
	ident, err := s.dirIdentity(path)
	if err != nil {
		return st, err
	}
	// 同批重放：同摘要同模式返回原状态，不同摘要或模式冲突。
	if old, err := s.loadBatch(m.BatchID); err == nil {
		if old.DeviceID != deviceID {
			return st, ErrDenied
		}
		if old.Digest != digest || old.Mode != mode {
			return st, ErrManifest
		}
		return s.statusLocked(old)
	}
	// 预检版本复核。
	pfDigest, err := moveproto.PreflightDigest(dirID, m.Files)
	if err != nil {
		return st, err
	}
	var pfDevice, pfDir, pfStored, pfMode string
	var pfExpires int64
	err = s.db.QueryRow(`SELECT device_id,dir_id,digest,expires,mode FROM move_preflight WHERE id=?`, preflightID).
		Scan(&pfDevice, &pfDir, &pfStored, &pfExpires, &pfMode)
	if err != nil || pfDevice != deviceID || pfDir != dirID || pfStored != pfDigest || pfMode != mode || s.now().UnixMilli() >= pfExpires {
		return st, ErrManifest
	}
	names := []string{}
	var total int64
	for _, f := range m.Files {
		if !moveproto.IsVideoName(f.Name) {
			return st, ErrInvalid
		}
		names = append(names, f.Name)
		total += f.Size
	}
	conflicts, err := s.nameConflicts(path, names)
	if err != nil {
		return st, err
	}
	if len(conflicts) > 0 {
		return st, ErrNameConflict
	}
	free, totalCap, err := volumeSpace(s.rootPath)
	if err != nil {
		return st, ErrOffline
	}
	other, err := activeReservedTx(s.db, m.BatchID)
	if err != nil {
		return st, err
	}
	reserved := 2 * total
	if free < other+reserved+margin(totalCap) {
		return st, ErrNoSpace
	}
	if s.quotaLimit > 0 {
		var used, qReserved int64
		month := monthKey(s.now())
		if err := s.db.QueryRow(`SELECT used,reserved FROM move_quota WHERE month=?`, month).Scan(&used, &qReserved); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return st, err
		}
		if used+qReserved+total > s.quotaLimit {
			return st, ErrQuota
		}
	}
	now := s.now().UnixMilli()
	gen := s.generation() // 单连接池：事务内不得再走池查询
	tx, err := s.db.Begin()
	if err != nil {
		return st, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO move_batches(`+batchCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		m.BatchID, deviceID, gen, s.volumeID, dirID, path, ident, s.epoch, raw, digest, mode,
		moveproto.StateQueued, 1, reserved, 0, 0, "", now, now); err != nil {
		return st, err
	}
	for _, f := range m.Files {
		if _, err := tx.Exec(`INSERT INTO move_files(batch_id,file_id,name,size,sha256,ord,durable,state,staging) VALUES(?,?,?,?,?,?,?,?,?)`,
			m.BatchID, f.FileID, f.Name, f.Size, f.SHA256, f.Order, 0, moveproto.FilePending, stagingRel(m.BatchID, f.FileID)); err != nil {
			return st, err
		}
	}
	if _, err := tx.Exec(`DELETE FROM move_preflight WHERE id=?`, preflightID); err != nil {
		return st, err
	}
	if err := tx.Commit(); err != nil {
		return st, err
	}
	// 排他新建暂存目录与文件；目录项同步。失败则整批失败，不宣称可传。
	if err := s.makeStaging(m.BatchID, m.Files); err != nil {
		s.failBatch(m.BatchID, ErrSync)
		return st, ErrSync
	}
	b, _ := s.loadBatch(m.BatchID)
	return s.statusLocked(b)
}

func (s *Sink) makeStaging(batchID string, files []moveproto.ManifestFile) error {
	for _, rel := range []string{batchDirRel(batchID), protectDirRel(batchID)} {
		if err := s.root.MkdirAll(filepath.FromSlash(rel), 0700); err != nil {
			return err
		}
	}
	for _, f := range files {
		rel := filepath.FromSlash(stagingRel(batchID, f.FileID))
		file, err := s.root.OpenFile(rel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0640)
		if err != nil {
			if os.IsExist(err) {
				continue // 恢复路径：已存在则核验归属
			}
			return err
		}
		file.Close()
	}
	if err := syncDir(filepath.Join(s.rootPath, filepath.FromSlash(batchDirRel(batchID)))); err != nil {
		return err
	}
	return nil
}

func (s *Sink) failBatch(batchID string, cause error) {
	tx, err := s.db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	_ = s.setBatchStateTx(tx, batchID, moveproto.StateFailed, cause.Error(), s.now().UnixMilli())
	_ = tx.Commit()
}

// statusLocked 组装权威状态（调用方持有 s.mu）。
func (s *Sink) statusLocked(b batchRow) (moveproto.BatchStatus, error) {
	st := moveproto.BatchStatus{
		BatchID: b.ID, State: b.State, Revision: b.Revision, Mode: b.Mode,
		Error: b.Error, Files: []moveproto.FileStatus{},
	}
	rows, err := s.db.Query(`SELECT file_id,name,size,sha256,ord,durable,state,error,final_identity FROM move_files WHERE batch_id=? ORDER BY ord`, b.ID)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var f moveproto.FileStatus
		if err := rows.Scan(&f.FileID, &f.Name, &f.Size, &f.SHA256, &f.Order, &f.DurableOffset, &f.State, &f.Error, &f.FinalIdentity); err != nil {
			return st, err
		}
		if f.State == moveproto.FilePublished {
			st.Published++
		}
		if f.State == moveproto.FileConflict {
			st.Conflicts++
		}
		st.Files = append(st.Files, f)
	}
	if err := rows.Err(); err != nil {
		return st, err
	}
	var opKind, opState string
	var progress, total int64
	err = s.db.QueryRow(`SELECT kind,state,progress,total FROM move_ops WHERE batch_id=? ORDER BY created DESC LIMIT 1`, b.ID).
		Scan(&opKind, &opState, &progress, &total)
	if err == nil && opKind == "verify" {
		st.VerifyProgress, st.VerifyTotal = progress, total
	}
	if b.State == moveproto.StateCommitted {
		st.CommitVersion = b.Revision
	}
	return st, nil
}

// Status 返回本人批次的权威状态。不可返回其他设备批次。
func (s *Sink) Status(deviceID, batchID string) (moveproto.BatchStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var st moveproto.BatchStatus
	b, err := s.loadBatch(batchID)
	if errors.Is(err, sql.ErrNoRows) {
		return st, ErrNotFound
	}
	if err != nil {
		return st, err
	}
	if b.DeviceID != deviceID {
		return st, ErrNotFound
	}
	if err := s.checkDevice(deviceID); err != nil {
		return st, err
	}
	return s.statusLocked(b)
}

// Seal 确认单文件收齐。全部收齐后异步启动目标盘回读；
// 重复提交返回同一操作。不能凭发送端哈希直接置为已校验。
func (s *Sink) Seal(deviceID, batchID, fileID string, size int64, sha string) (moveproto.BatchStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var st moveproto.BatchStatus
	if err := s.checkDevice(deviceID); err != nil {
		return st, err
	}
	b, err := s.loadBatch(batchID)
	if errors.Is(err, sql.ErrNoRows) {
		return st, ErrNotFound
	}
	if err != nil {
		return st, err
	}
	if b.DeviceID != deviceID {
		return st, ErrNotFound
	}
	if b.Cancel != 0 || b.State == moveproto.StateCancelled {
		return st, ErrState
	}
	var fName, fSHA string
	var fSize, durable int64
	var fState string
	err = s.db.QueryRow(`SELECT name,size,sha256,durable,state FROM move_files WHERE batch_id=? AND file_id=?`, batchID, fileID).
		Scan(&fName, &fSize, &fSHA, &durable, &fState)
	if errors.Is(err, sql.ErrNoRows) {
		return st, ErrNotFound
	}
	if err != nil {
		return st, err
	}
	if size != fSize || sha != fSHA {
		return st, ErrManifest
	}
	if durable != fSize {
		return st, ErrOffset
	}
	now := s.now().UnixMilli()
	tx, err := s.db.Begin()
	if err != nil {
		return st, err
	}
	defer tx.Rollback()
	if fState == moveproto.FileReceiving || fState == moveproto.FilePending {
		if _, err := tx.Exec(`UPDATE move_files SET state=? WHERE batch_id=? AND file_id=?`, moveproto.FileSealed, batchID, fileID); err != nil {
			return st, err
		}
	}
	// 全部收齐 → 校验阶段。
	var pending int
	if err := tx.QueryRow(`SELECT count(*) FROM move_files WHERE batch_id=? AND state NOT IN (?,?,?)`,
		batchID, moveproto.FileSealed, moveproto.FileVerified, moveproto.FilePublished).Scan(&pending); err != nil {
		return st, err
	}
	if pending == 0 && b.PauseUser == 0 && b.State != moveproto.StateVerifying && b.State != moveproto.StatePublishing && b.State != moveproto.StateCommitted {
		if err := s.setBatchStateTx(tx, batchID, moveproto.StateVerifying, "", now); err != nil {
			return st, err
		}
	} else if err := bumpRevisionTx(tx, batchID, now); err != nil {
		return st, err
	}
	if err := tx.Commit(); err != nil {
		return st, err
	}
	b, _ = s.loadBatch(batchID)
	if b.State == moveproto.StateVerifying && s.jobRunning(batchID, "verify") == "" {
		if _, err := s.startJob(batchID, "verify"); err != nil {
			return st, err
		}
	}
	return s.statusLocked(b)
}

// Publish 在全部暂存回读通过后启动逐个无覆盖发布。重复提交返回同一操作。
func (s *Sink) Publish(deviceID, batchID, digest string, revision int64) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkDevice(deviceID); err != nil {
		return "", err
	}
	b, err := s.loadBatch(batchID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if b.DeviceID != deviceID {
		return "", ErrNotFound
	}
	if b.Digest != digest {
		return "", ErrManifest
	}
	if b.Cancel != 0 {
		return "", ErrState
	}
	if opID := s.jobRunning(batchID, "publish"); opID != "" {
		return opID, nil
	}
	if b.State == moveproto.StateCommitted {
		return "", ErrState
	}
	if b.State != moveproto.StateVerifying && b.State != moveproto.StatePublishing {
		return "", ErrState
	}
	if revision != 0 && revision != b.Revision {
		return "", ErrState
	}
	var notVerified int
	if err := s.db.QueryRow(`SELECT count(*) FROM move_files WHERE batch_id=? AND state<>? AND state<>?`,
		batchID, moveproto.FileVerified, moveproto.FilePublished).Scan(&notVerified); err != nil {
		return "", err
	}
	if notVerified > 0 {
		return "", ErrState
	}
	return s.startJob(batchID, "publish")
}

// Receipt 经当前授权复核后出具绑定本次挑战的整批凭据。
func (s *Sink) Receipt(deviceID, batchID, digest, challenge string) (moveproto.Receipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var r moveproto.Receipt
	if err := s.checkDevice(deviceID); err != nil {
		return r, err
	}
	if !validChallenge(challenge) {
		return r, ErrInvalid
	}
	b, err := s.loadBatch(batchID)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	if b.DeviceID != deviceID {
		return r, ErrNotFound
	}
	if b.Digest != digest || b.State != moveproto.StateCommitted {
		return r, ErrState
	}
	// 出具前再次确认卷与目录身份未变。
	if _, err := s.deviceDir(b.DeviceID, b.DirID); err != nil {
		return r, err
	}
	// 回执绑定用户最初确认的清单目录。当前挂载引用仅在服务端重新核验后使用。
	manifest, err := moveproto.ParseManifest(b.Manifest)
	if err != nil {
		return r, ErrManifest
	}
	now := s.now()
	r = moveproto.Receipt{
		Protocol: moveproto.Version, ReceiptID: randomID(), Challenge: challenge,
		Instance: s.meta("instance"), Generation: s.generation(), BatchID: batchID, Digest: digest,
		VolumeID: s.volumeID, Epoch: s.epoch, DirID: manifest.DirID, CommitVersion: b.Revision,
		Protection: "copy", Expires: now.Add(10 * time.Minute).UnixMilli(), Files: []moveproto.ReceiptFile{},
	}
	rows, err := s.db.Query(`SELECT file_id,name,size,sha256,final_identity,state FROM move_files WHERE batch_id=? ORDER BY ord`, batchID)
	if err != nil {
		return r, err
	}
	defer rows.Close()
	for rows.Next() {
		var f moveproto.ReceiptFile
		var state string
		if err := rows.Scan(&f.FileID, &f.Name, &f.Size, &f.SHA256, &f.FinalIdentity, &state); err != nil {
			return r, err
		}
		if state != moveproto.FilePublished || f.FinalIdentity == "" {
			return r, ErrState
		}
		r.Files = append(r.Files, f)
	}
	if err := rows.Err(); err != nil {
		return r, err
	}
	body, _ := json.Marshal(r)
	if _, err := s.db.Exec(`INSERT INTO move_receipts(id,batch_id,digest,challenge,commit_version,body,expires,created) VALUES(?,?,?,?,?,?,?,?)`,
		r.ReceiptID, batchID, digest, challenge, r.CommitVersion, body, r.Expires, now.UnixMilli()); err != nil {
		return r, err
	}
	return r, nil
}

func validChallenge(c string) bool {
	if len(c) < 16 || len(c) > 64 {
		return false
	}
	_, err := hex.DecodeString(c)
	return err == nil
}

// Pause 用户暂停。停点为分块或单文件提交边界；跨重启保留。
func (s *Sink) Pause(deviceID, batchID string, revision int64) (moveproto.BatchStatus, error) {
	return s.transition(deviceID, batchID, revision, "pause")
}

// Resume 恢复。用户暂停优先于自动恢复。
func (s *Sink) Resume(deviceID, batchID string, revision int64) (moveproto.BatchStatus, error) {
	return s.transition(deviceID, batchID, revision, "resume")
}

// Cancel 取消。禁用源删除（阶段 C 本无删除），保留已发布目标与受控暂存。
func (s *Sink) Cancel(deviceID, batchID string, revision int64) (moveproto.BatchStatus, error) {
	return s.transition(deviceID, batchID, revision, "cancel")
}

func (s *Sink) transition(deviceID, batchID string, revision int64, action string) (moveproto.BatchStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var st moveproto.BatchStatus
	if err := s.checkDevice(deviceID); err != nil {
		return st, err
	}
	b, err := s.loadBatch(batchID)
	if errors.Is(err, sql.ErrNoRows) {
		return st, ErrNotFound
	}
	if err != nil {
		return st, err
	}
	if b.DeviceID != deviceID {
		return st, ErrNotFound
	}
	if revision != 0 && revision != b.Revision {
		return st, ErrState
	}
	if b.State == moveproto.StateCommitted || b.State == moveproto.StateCancelled {
		return st, ErrState
	}
	now := s.now().UnixMilli()
	tx, err := s.db.Begin()
	if err != nil {
		return st, err
	}
	defer tx.Rollback()
	switch action {
	case "pause":
		if _, err := tx.Exec(`UPDATE move_batches SET pause_user=1, state=?, updated=? WHERE id=?`, moveproto.StatePaused, now, batchID); err != nil {
			return st, err
		}
	case "resume":
		if b.PauseUser == 0 {
			return st, ErrState
		}
		next := moveproto.StateTransferring
		var sealed int
		if err := tx.QueryRow(`SELECT count(*) FROM move_files WHERE batch_id=? AND state IN (?,?,?)`,
			batchID, moveproto.FileSealed, moveproto.FileVerified, moveproto.FilePublished).Scan(&sealed); err != nil {
			return st, err
		}
		_ = sealed
		if allSealedTx(tx, batchID) {
			next = moveproto.StateVerifying
		}
		if _, err := tx.Exec(`UPDATE move_batches SET pause_user=0, state=?, updated=? WHERE id=?`, next, now, batchID); err != nil {
			return st, err
		}
	case "cancel":
		if _, err := tx.Exec(`UPDATE move_batches SET cancel_intent=1, updated=? WHERE id=?`, now, batchID); err != nil {
			return st, err
		}
		// 已发布保留；预留降为未发布暂存实际占用。
		var occupied int64
		if err := tx.QueryRow(`SELECT coalesce(sum(durable),0) FROM move_files WHERE batch_id=? AND state<>?`, batchID, moveproto.FilePublished).Scan(&occupied); err != nil {
			return st, err
		}
		if _, err := tx.Exec(`UPDATE move_batches SET reserved=?, state=?, updated=? WHERE id=?`, occupied, moveproto.StateCancelled, now, batchID); err != nil {
			return st, err
		}
	}
	if err := bumpRevisionTx(tx, batchID, now); err != nil {
		return st, err
	}
	if err := tx.Commit(); err != nil {
		return st, err
	}
	if action == "resume" {
		b, _ = s.loadBatch(batchID)
		if b.State == moveproto.StateVerifying && s.jobRunning(batchID, "verify") == "" {
			if _, err := s.startJob(batchID, "verify"); err != nil {
				return st, err
			}
		}
	}
	b, _ = s.loadBatch(batchID)
	return s.statusLocked(b)
}

func allSealedTx(tx *sql.Tx, batchID string) bool {
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM move_files WHERE batch_id=? AND state NOT IN (?,?,?)`,
		batchID, moveproto.FileSealed, moveproto.FileVerified, moveproto.FilePublished).Scan(&n); err != nil {
		return false
	}
	return n == 0
}

// CleanupStaging 是管理员维护操作：只清理已验证归属的未提交暂存。
// 已发布正式文件与保护副本（已发布项）绝不触碰；未识别文件一律保留。
func (s *Sink) CleanupStaging(batchID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := s.loadBatch(batchID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if b.State != moveproto.StateCancelled && b.State != moveproto.StateFailed {
		return ErrState
	}
	rows, err := s.db.Query(`SELECT file_id,staging,protect,state FROM move_files WHERE batch_id=?`, batchID)
	if err != nil {
		return err
	}
	type rec struct{ fileID, staging, protect, state string }
	list := []rec{}
	for rows.Next() {
		var r rec
		if err := rows.Scan(&r.fileID, &r.staging, &r.protect, &r.state); err != nil {
			rows.Close()
			return err
		}
		list = append(list, r)
	}
	rows.Close()
	for _, r := range list {
		if r.state == moveproto.FilePublished {
			continue
		}
		for _, rel := range []string{r.staging, r.protect} {
			if rel == "" {
				continue
			}
			li, err := s.root.Lstat(filepath.FromSlash(rel))
			if err != nil || !li.Mode().IsRegular() {
				continue // 未识别或非常规：保留
			}
			if s.nlink(rel) > 1 {
				continue
			}
			if err := s.root.Remove(filepath.FromSlash(rel)); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	// 仅当目录为空时移除批次目录；残留未识别文件保留。
	for _, rel := range []string{batchDirRel(batchID), protectDirRel(batchID)} {
		_ = s.root.Remove(filepath.FromSlash(rel))
	}
	_, err = s.db.Exec(`UPDATE move_batches SET reserved=0, updated=? WHERE id=?`, s.now().UnixMilli(), batchID)
	return err
}

// recoverBatches 在启动时对账：崩溃预留核销、运行中任务复位、
// 卷/目录身份复核、暂存与账本核对、发布意图对账。正式文件永不截断。
func (s *Sink) recoverBatches() error {
	if err := s.quotaCrashRecover(); err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE move_ops SET state='failed', error='进程重启' WHERE state='running'`); err != nil {
		return err
	}
	rows, err := s.db.Query(`SELECT `+batchCols+` FROM move_batches WHERE state IN (?,?,?,?,?,?)`,
		moveproto.StateQueued, moveproto.StateTransferring, moveproto.StatePaused, moveproto.StateVerifying, moveproto.StatePublishing, moveproto.StateCommitted)
	if err != nil {
		return err
	}
	list := []batchRow{}
	for rows.Next() {
		b, err := scanBatch(rows)
		if err != nil {
			rows.Close()
			return err
		}
		list = append(list, b)
	}
	rows.Close()
	for _, b := range list {
		s.recoverOne(b)
	}
	return nil
}

func (s *Sink) recoverOne(b batchRow) {
	now := s.now().UnixMilli()
	fail := func(msg string) {
		tx, err := s.db.Begin()
		if err != nil {
			return
		}
		defer tx.Rollback()
		_ = s.setBatchStateTx(tx, b.ID, moveproto.StateReview, msg, now)
		_ = tx.Commit()
	}
	if err := s.checkDevice(b.DeviceID); err != nil {
		fail("授权已失效")
		return
	}
	// 卷与目录身份复核：全部一致才允许恢复并签发新目录引用。
	ident, err := s.dirIdentity(b.DirPath)
	if err != nil || ident != b.DirIdent {
		fail("目标卷或目录已变化")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	newDir, err := s.issueDirTx(tx, b.DirPath)
	if err != nil {
		tx.Rollback()
		fail("目录引用签发失败")
		return
	}
	if _, err := tx.Exec(`UPDATE move_batches SET dir_id=?, epoch=?, updated=? WHERE id=?`, newDir, s.epoch, now, b.ID); err != nil {
		return
	}
	if err := tx.Commit(); err != nil {
		return
	}
	if b.State == moveproto.StateCommitted {
		return
	}
	// 逐文件对账。
	files, err := s.db.Query(`SELECT file_id,name,size,sha256,durable,state,staging,protect,publish_intent,final_identity FROM move_files WHERE batch_id=? ORDER BY ord`, b.ID)
	if err != nil {
		return
	}
	type frow struct {
		id, name, sha, state, staging, protect, finalIdent string
		size, durable                                      int64
		intent                                             int
	}
	list := []frow{}
	for files.Next() {
		var f frow
		if err := files.Scan(&f.id, &f.name, &f.size, &f.sha, &f.durable, &f.state, &f.staging, &f.protect, &f.intent, &f.finalIdent); err != nil {
			files.Close()
			return
		}
		list = append(list, f)
	}
	files.Close()
	for _, f := range list {
		switch {
		case f.state == moveproto.FilePublished:
			// 正式文件必须仍在且身份一致；不重算全哈希（重启代价），身份+长度核对。
			rel := filepath.ToSlash(filepath.Join(b.DirPath, f.name))
			li, err := s.root.Lstat(filepath.FromSlash(rel))
			if err != nil || !li.Mode().IsRegular() || li.Size() != f.size {
				fail("已发布文件缺失或变化")
				return
			}
			if ident, err := s.fileIdentityRel(rel); err != nil || ident != f.finalIdent {
				fail("已发布文件身份变化")
				return
			}
		case f.intent == 1:
			// 发布意图已落库但未完成：按原意图与实际文件对账。
			target := filepath.FromSlash(filepath.Join(b.DirPath, f.name))
			if li, err := s.root.Lstat(target); err == nil && li.Mode().IsRegular() && li.Size() == f.size {
				if sum, err := s.hashRel(filepath.ToSlash(filepath.Join(b.DirPath, f.name))); err == nil && sum == f.sha {
					ident, _ := s.fileIdentityRel(filepath.ToSlash(filepath.Join(b.DirPath, f.name)))
					_, _ = s.db.Exec(`UPDATE move_files SET state=?, final_identity=? WHERE batch_id=? AND file_id=?`,
						moveproto.FilePublished, ident, b.ID, f.id)
					continue
				}
				fail("发布目标内容不符")
				return
			}
			// 目标不在：暂存仍在则留待重试，否则人工核对。
			if li, err := s.root.Lstat(filepath.FromSlash(f.staging)); err != nil || !li.Mode().IsRegular() {
				fail("发布中间态证据缺失")
				return
			}
		default:
			// 暂存与账本核对：长于账本只截断本任务暂存；短于账本人工核对。
			li, err := s.root.Lstat(filepath.FromSlash(f.staging))
			if err != nil {
				if f.durable > 0 {
					fail("暂存文件缺失")
					return
				}
				continue
			}
			if !li.Mode().IsRegular() || s.nlink(f.staging) > 1 {
				fail("暂存文件身份异常")
				return
			}
			if li.Size() < f.durable {
				fail("暂存短于账本")
				return
			}
			if li.Size() > f.durable {
				file, err := s.root.OpenFile(filepath.FromSlash(f.staging), os.O_WRONLY, 0)
				if err != nil {
					fail("暂存无法打开")
					return
				}
				err = file.Truncate(f.durable)
				if err == nil {
					err = file.Sync()
				}
				file.Close()
				if err != nil {
					fail("暂存回退失败")
					return
				}
			}
		}
	}
	// 发布中断的批次回到可重试状态；校验中断保持 verifying 等待重新 seal。
	if b.State == moveproto.StatePublishing {
		tx, err := s.db.Begin()
		if err != nil {
			return
		}
		defer tx.Rollback()
		_ = s.setBatchStateTx(tx, b.ID, moveproto.StateVerifying, "", now)
		_ = tx.Commit()
	}
}

// hashRel 流式计算相对路径文件 SHA-256（内存与文件大小无关）。
func (s *Sink) hashRel(rel string) (string, error) {
	f, err := s.root.Open(filepath.FromSlash(rel))
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 1<<20)
	for {
		if err := s.jobCtx.Err(); err != nil {
			return "", err
		}
		n, err := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (s *Sink) fileIdentityRel(rel string) (string, error) {
	f, err := s.root.Open(filepath.FromSlash(rel))
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	return fileKey(f, info)
}
