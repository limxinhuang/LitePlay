package movesink

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"

	"liteplay/server/internal/moveproto"
)

// PermitTTL 是单文件清理许可有效期。许可绑定本次挑战与当前身份，
// 过期必须重新核验，禁止拿几小时前的结果直接删文件。
const PermitTTL = 2 * time.Minute

// DefaultProtectRetention 是保护副本的恢复保留期：Windows 完成对账、
// 正式文件再验无误后，仍须经管理员可见的保留期才可释放。
const DefaultProtectRetention = 24 * time.Hour

// cleanupJobParams 是后台清理核验任务的启动参数（opID -> 参数）。
type cleanupJobParams struct {
	fileID           string
	challenge        string
	receiptID        string
	expectedIdentity string
}

// CleanupCheck 在每份源文件删除前查询单文件清理许可。
// 先做短请求可达的权威检查（归属、模式、回执、代次、身份），
// 正式目标与保护副本的完整重新核验由后台任务执行，状态轮询取许可。
// 应答不含任何 Windows 路径。
func (s *Sink) CleanupCheck(deviceID, batchID, receiptID, fileID, challenge, expectedIdentity string) (moveproto.CleanupCheckResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var res moveproto.CleanupCheckResult
	if err := s.checkDevice(deviceID); err != nil {
		return res, err
	}
	if !validChallenge(challenge) || receiptID == "" || fileID == "" || expectedIdentity == "" {
		return res, ErrInvalid
	}
	b, err := s.loadBatch(batchID)
	if errors.Is(err, sql.ErrNoRows) {
		return res, ErrNotFound
	}
	if err != nil {
		return res, err
	}
	if b.DeviceID != deviceID {
		return res, ErrNotFound
	}
	// 仅复制批次永远拿不到清理许可（D01）；取消批次禁用清理（D15）。
	if b.Mode != "move" || b.State != moveproto.StateCommitted || b.Cancel != 0 {
		return res, ErrState
	}
	if _, err := s.deviceDir(b.DeviceID, b.DirID); err != nil {
		return res, err
	}
	r, err := s.loadReceiptLocked(receiptID, batchID)
	if err != nil {
		return res, err
	}
	manifest, err := moveproto.ParseManifest(b.Manifest)
	if err != nil || r.Digest != b.Digest || r.CommitVersion != b.Revision || r.DirID != manifest.DirID ||
		r.VolumeID != s.volumeID || r.Epoch != s.epoch || r.Generation != s.generation() {
		return res, ErrState
	}
	var name, sha, finalIdent, protect, state string
	var size int64
	err = s.db.QueryRow(`SELECT name,size,sha256,final_identity,protect,state FROM move_files WHERE batch_id=? AND file_id=?`,
		batchID, fileID).Scan(&name, &size, &sha, &finalIdent, &protect, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return res, ErrNotFound
	}
	if err != nil {
		return res, err
	}
	if state != moveproto.FilePublished || finalIdent == "" || protect == "" || finalIdent != expectedIdentity {
		return res, ErrState
	}
	// 已有记录：已对账不重复签发（D17）；同挑战且许可有效时快速复核
	// 身份后幂等返回；同挑战但核验失败或许可过期返回稳定错误；
	// 新挑战允许重新核验（用户显式重试，D16）。
	var oldAction, oldChallenge, oldTarget, oldProtect, oldResult string
	var oldExpires, oldTargetSize, oldTargetMtime, oldProtectSize, oldProtectMtime int64
	err = s.db.QueryRow(`SELECT action_id,challenge,target_identity,protect_identity,result,permit_expires,target_size,target_mtime,protect_size,protect_mtime FROM move_cleanups WHERE batch_id=? AND file_id=?`,
		batchID, fileID).Scan(&oldAction, &oldChallenge, &oldTarget, &oldProtect, &oldResult, &oldExpires,
		&oldTargetSize, &oldTargetMtime, &oldProtectSize, &oldProtectMtime)
	if err == nil {
		if oldResult == moveproto.CleanupDeleted {
			return res, ErrState // 已清理，不重复签发（D17）
		}
		if oldChallenge == challenge {
			if oldResult != "" {
				return res, ErrState // 本挑战已对账为失败/未知
			}
			if oldAction != "" && s.now().UnixMilli() < oldExpires {
				targetRel := filepath.ToSlash(filepath.Join(b.DirPath, name))
				// 对象 ID＋大小＋修改时间逐项复核：同对象原地改写也要暴露（D07/D10）。
				if s.identityUnchanged(targetRel, oldTarget) && s.identityUnchanged(protect, oldProtect) &&
					s.sizeMtimeUnchanged(targetRel, oldTargetSize, oldTargetMtime) &&
					s.sizeMtimeUnchanged(protect, oldProtectSize, oldProtectMtime) {
					res.State = moveproto.CleanupReady
					res.Permit = &moveproto.CleanupPermit{ActionID: oldAction, FileID: fileID, Challenge: challenge,
						TargetIdentity: oldTarget, Expires: oldExpires}
					return res, nil
				}
				// 身份变化：作废许可，重新核验（D07）。
				if _, err := s.db.Exec(`DELETE FROM move_cleanups WHERE batch_id=? AND file_id=?`, batchID, fileID); err != nil {
					return res, err
				}
			} else {
				// 本挑战核验失败或许可已过期：不自动重启，引擎停止或换新挑战重试。
				return res, ErrState
			}
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return res, err
	}
	kind := "cleanup/" + fileID
	if op := s.jobRunning(batchID, kind); op != "" {
		res.State = moveproto.CleanupVerifying
		res.OpID = op
		return res, nil
	}
	op, err := s.startCleanupJob(batchID, kind, cleanupJobParams{
		fileID: fileID, challenge: challenge, receiptID: receiptID, expectedIdentity: expectedIdentity})
	if err != nil {
		return res, err
	}
	res.State = moveproto.CleanupVerifying
	res.OpID = op
	return res, nil
}

// loadReceiptLocked 读取并校验收据有效期（调用方持有 s.mu）。
func (s *Sink) loadReceiptLocked(receiptID, batchID string) (moveproto.Receipt, error) {
	var r moveproto.Receipt
	var body []byte
	var expires int64
	err := s.db.QueryRow(`SELECT body,expires FROM move_receipts WHERE id=? AND batch_id=?`, receiptID, batchID).Scan(&body, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	if s.now().UnixMilli() >= expires {
		return r, ErrState
	}
	if json.Unmarshal(body, &r) != nil {
		return r, ErrState
	}
	return r, nil
}

// identityUnchanged 快速复核文件对象身份（卷＋对象 ID）。
func (s *Sink) identityUnchanged(rel, want string) bool {
	ident, err := s.fileIdentityRel(rel)
	return err == nil && ident == want
}

// sizeMtimeUnchanged 复核长度与修改时间：对象 ID 不变的原地改写
// （同长度覆盖、时间戳回写）也必须被快速复核捕获。
func (s *Sink) sizeMtimeUnchanged(rel string, size, mtime int64) bool {
	li, err := s.root.Lstat(filepath.FromSlash(rel))
	return err == nil && li.Mode().IsRegular() && li.Size() == size && li.ModTime().UnixNano() == mtime
}

// startCleanupJob 登记并启动单文件清理核验任务（调用方持有 s.mu）。
func (s *Sink) startCleanupJob(batchID, kind string, p cleanupJobParams) (string, error) {
	id := randomID()
	now := s.now().UnixMilli()
	if _, err := s.db.Exec(`INSERT INTO move_ops(id,batch_id,kind,state,progress,total,created,updated) VALUES(?,?,?,'running',0,1,?,?)`,
		id, batchID, kind, now, now); err != nil {
		return "", err
	}
	s.jobs[id] = true
	s.cleanupParams[id] = p
	s.jobsWG.Add(1)
	go func() {
		defer s.jobsWG.Done()
		s.runCleanupVerify(id, batchID, p)
	}()
	return id, nil
}

// runCleanupVerify 完整重新核验正式目标与保护副本，再签发许可。
// 长 IO 不持有状态锁；签发前再次复核授权、代次、取消与身份。
func (s *Sink) runCleanupVerify(opID, batchID string, p cleanupJobParams) {
	fail := func(msg string) {
		s.recordCleanupFailure(batchID, p)
		s.finishJob(opID, "failed", msg)
	}
	b, err := s.gate(batchID)
	if err != nil {
		fail("批次已停止")
		return
	}
	s.mu.Lock()
	var name, sha, finalIdent, protect, state string
	var size int64
	err = s.db.QueryRow(`SELECT name,size,sha256,final_identity,protect,state FROM move_files WHERE batch_id=? AND file_id=?`,
		batchID, p.fileID).Scan(&name, &size, &sha, &finalIdent, &protect, &state)
	s.mu.Unlock()
	if err != nil || state != moveproto.FilePublished || finalIdent != p.expectedIdentity {
		fail("文件状态不符")
		return
	}
	targetRel := filepath.ToSlash(filepath.Join(b.DirPath, name))
	// 正式目标：身份、长度、完整回读。SMB 改写立即在此暴露（D07）。
	ident, err := s.fileIdentityRel(targetRel)
	if err != nil || ident != finalIdent {
		fail("正式目标身份变化")
		return
	}
	tli, err := s.root.Lstat(filepath.FromSlash(targetRel))
	if err != nil || !tli.Mode().IsRegular() || tli.Size() != size {
		fail("正式目标不符")
		return
	}
	targetSize, targetMtime := tli.Size(), tli.ModTime().UnixNano()
	var progress int64
	sum, err := s.hashFileCtx(s.jobCtx, targetRel, opID, &progress)
	if err != nil || sum != sha {
		fail("正式目标校验失败")
		return
	}
	// 保护副本：独立、单链接、身份与内容一致。
	pli, err := s.root.Lstat(filepath.FromSlash(protect))
	if err != nil || !pli.Mode().IsRegular() || pli.Size() != size || s.nlink(protect) > 1 {
		fail("保护副本不可用")
		return
	}
	protectSize, protectMtime := pli.Size(), pli.ModTime().UnixNano()
	protectIdent, err := s.fileIdentityRel(protect)
	if err != nil {
		fail("保护副本身份读取失败")
		return
	}
	psum, err := s.hashFileCtx(s.jobCtx, protect, opID, &progress)
	if err != nil || psum != sha {
		fail("保护副本校验失败")
		return
	}
	// 签发前复核：授权、代次、取消、回执有效期、身份未变。
	s.mu.Lock()
	b2, err := s.loadBatch(batchID)
	if err != nil || b2.Mode != "move" || b2.State != moveproto.StateCommitted || b2.Cancel != 0 {
		s.mu.Unlock()
		fail("批次已停止")
		return
	}
	if err := s.checkDevice(b2.DeviceID); err != nil {
		s.mu.Unlock()
		fail("授权失效")
		return
	}
	r, err := s.loadReceiptLocked(p.receiptID, batchID)
	if err != nil || r.Generation != s.generation() || r.CommitVersion != b2.Revision {
		s.mu.Unlock()
		fail("回执失效")
		return
	}
	if _, err := s.deviceDir(b2.DeviceID, b2.DirID); err != nil {
		s.mu.Unlock()
		fail("目录身份变化")
		return
	}
	if !s.identityUnchanged(targetRel, finalIdent) || !s.identityUnchanged(protect, protectIdent) ||
		!s.sizeMtimeUnchanged(targetRel, targetSize, targetMtime) || !s.sizeMtimeUnchanged(protect, protectSize, protectMtime) {
		s.mu.Unlock()
		fail("身份变化")
		return
	}
	var oldResult string
	err = s.db.QueryRow(`SELECT result FROM move_cleanups WHERE batch_id=? AND file_id=?`, batchID, p.fileID).Scan(&oldResult)
	if err == nil && oldResult == moveproto.CleanupDeleted {
		s.mu.Unlock()
		fail("已对账")
		return
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.mu.Unlock()
		fail("状态读取失败")
		return
	}
	action := randomID()
	expires := s.now().Add(PermitTTL).UnixMilli()
	if _, err := s.db.Exec(`INSERT INTO move_cleanups(batch_id,file_id,action_id,receipt_id,challenge,generation,target_identity,protect_identity,target_size,target_mtime,protect_size,protect_mtime,permit_expires)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(batch_id,file_id) DO UPDATE SET action_id=excluded.action_id, receipt_id=excluded.receipt_id,
		challenge=excluded.challenge, generation=excluded.generation, target_identity=excluded.target_identity,
		protect_identity=excluded.protect_identity, target_size=excluded.target_size, target_mtime=excluded.target_mtime,
		protect_size=excluded.protect_size, protect_mtime=excluded.protect_mtime, permit_expires=excluded.permit_expires,
		result='', result_time=0`,
		batchID, p.fileID, action, p.receiptID, p.challenge, s.generation(), finalIdent, protectIdent,
		targetSize, targetMtime, protectSize, protectMtime, expires); err != nil {
		s.mu.Unlock()
		fail("许可写入失败")
		return
	}
	s.mu.Unlock()
	s.finishJob(opID, "done", "")
}

// recordCleanupFailure 记录本次失败的挑战：同挑战轮询得到稳定错误，
// 新挑战重试可重新核验。不签发许可；已对账记录绝不覆盖。
func (s *Sink) recordCleanupFailure(batchID string, p cleanupJobParams) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = s.db.Exec(`INSERT INTO move_cleanups(batch_id,file_id,action_id,receipt_id,challenge,generation,target_identity,protect_identity,permit_expires)
		VALUES(?,?,?,?,?,?,?,?,0)
		ON CONFLICT(batch_id,file_id) DO UPDATE SET action_id='', challenge=excluded.challenge,
		permit_expires=0, target_identity='', protect_identity='', target_size=0, target_mtime=0,
		protect_size=0, protect_mtime=0 WHERE move_cleanups.result<>'deleted'`,
		batchID, p.fileID, "", p.receiptID, p.challenge, s.generation(), "", "")
}

// CleanupResult 记录 Windows 清理结果，仅作对账与保护副本生命周期管理。
// 撤销后仍允许对账已发生的动作，但不再签发新许可。
func (s *Sink) CleanupResult(deviceID, batchID, fileID, actionID, result string) (moveproto.CleanupSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var sum moveproto.CleanupSummary
	b, err := s.loadBatch(batchID)
	if errors.Is(err, sql.ErrNoRows) {
		return sum, ErrNotFound
	}
	if err != nil {
		return sum, err
	}
	if b.DeviceID != deviceID {
		return sum, ErrNotFound
	}
	if result != moveproto.CleanupDeleted && result != moveproto.CleanupFailed && result != moveproto.CleanupUnknown {
		return sum, ErrInvalid
	}
	var storedAction, storedResult string
	err = s.db.QueryRow(`SELECT action_id,result FROM move_cleanups WHERE batch_id=? AND file_id=?`, batchID, fileID).Scan(&storedAction, &storedResult)
	if errors.Is(err, sql.ErrNoRows) {
		return sum, ErrNotFound
	}
	if err != nil {
		return sum, err
	}
	if storedAction != actionID {
		return sum, ErrState
	}
	if storedResult != "" {
		if storedResult != result {
			return sum, ErrState
		}
		return s.cleanupSummaryLocked(batchID)
	}
	if _, err := s.db.Exec(`UPDATE move_cleanups SET result=?, result_time=? WHERE batch_id=? AND file_id=?`,
		result, s.now().UnixMilli(), batchID, fileID); err != nil {
		return sum, err
	}
	return s.cleanupSummaryLocked(batchID)
}

// cleanupSummaryLocked 统计批次清理计数（调用方持有 s.mu）。
func (s *Sink) cleanupSummaryLocked(batchID string) (moveproto.CleanupSummary, error) {
	var sum moveproto.CleanupSummary
	var total int
	if err := s.db.QueryRow(`SELECT count(*) FROM move_files WHERE batch_id=?`, batchID).Scan(&total); err != nil {
		return sum, err
	}
	rows, err := s.db.Query(`SELECT result FROM move_cleanups WHERE batch_id=?`, batchID)
	if err != nil {
		return sum, err
	}
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			return sum, err
		}
		seen++
		switch r {
		case moveproto.CleanupDeleted:
			sum.Deleted++
		case moveproto.CleanupFailed:
			sum.Retained++
		case moveproto.CleanupUnknown:
			sum.Unknown++
		default:
			sum.Retained++
		}
	}
	if err := rows.Err(); err != nil {
		return sum, err
	}
	sum.Retained += total - seen
	sum.Complete = sum.Deleted == total
	return sum, nil
}

// CleanupOverview 返回批次清理计数（状态查询用）。
func (s *Sink) CleanupOverview(batchID string) (moveproto.CleanupSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cleanupSummaryLocked(batchID)
}

// ReleaseProtect 由管理员触发：仅释放已完成对账、超过恢复保留期、
// 且正式文件再验无误的单份保护副本。绝不按目录递归清空。
func (s *Sink) ReleaseProtect(batchID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := s.loadBatch(batchID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	rows, err := s.db.Query(`SELECT c.file_id, f.name, f.size, f.sha256, f.final_identity, c.protect_identity, c.result_time
		FROM move_cleanups c JOIN move_files f ON f.batch_id=c.batch_id AND f.file_id=c.file_id
		WHERE c.batch_id=? AND c.result=? AND c.protect_released=0`, batchID, moveproto.CleanupDeleted)
	if err != nil {
		return 0, err
	}
	type cand struct {
		fileID, name, sha, finalIdent, protectIdent string
		size                                        int64
		resultTime                                  int64
	}
	list := []cand{}
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.fileID, &c.name, &c.size, &c.sha, &c.finalIdent, &c.protectIdent, &c.resultTime); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	retention := s.protectRetention
	if retention <= 0 {
		retention = DefaultProtectRetention
	}
	released := 0
	for _, c := range list {
		if s.now().UnixMilli() < c.resultTime+retention.Milliseconds() {
			continue
		}
		targetRel := filepath.ToSlash(filepath.Join(b.DirPath, c.name))
		protect := protectRel(batchID, c.fileID)
		// 释放前正式文件再验：身份与内容仍须一致。
		if !s.identityUnchanged(targetRel, c.finalIdent) || !s.identityUnchanged(protect, c.protectIdent) {
			continue
		}
		if sum, err := s.hashRel(targetRel); err != nil || sum != c.sha {
			continue
		}
		if err := s.root.Remove(filepath.FromSlash(protect)); err != nil {
			continue
		}
		if _, err := s.db.Exec(`UPDATE move_cleanups SET protect_released=1 WHERE batch_id=? AND file_id=?`, batchID, c.fileID); err != nil {
			return released, err
		}
		released++
	}
	return released, nil
}
