package movesink

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"time"

	"liteplay/server/internal/moveproto"
)

// jobRunning 返回批次当前运行中的任务编号（调用方持有 s.mu）。
func (s *Sink) jobRunning(batchID, kind string) string {
	var id string
	err := s.db.QueryRow(`SELECT id FROM move_ops WHERE batch_id=? AND kind=? AND state='running' ORDER BY created DESC LIMIT 1`,
		batchID, kind).Scan(&id)
	if err != nil || !s.jobs[id] {
		return ""
	}
	return id
}

// startJob 登记并启动后台任务（调用方持有 s.mu）。长 IO 不持有状态锁，
// 状态查询与撤销不被全片校验阻塞。
func (s *Sink) startJob(batchID, kind string) (string, error) {
	var total int64
	if kind == "verify" {
		if err := s.db.QueryRow(`SELECT coalesce(sum(size),0) FROM move_files WHERE batch_id=?`, batchID).Scan(&total); err != nil {
			return "", err
		}
	} else {
		var n int64
		if err := s.db.QueryRow(`SELECT count(*) FROM move_files WHERE batch_id=?`, batchID).Scan(&n); err != nil {
			return "", err
		}
		total = n
	}
	id := randomID()
	now := s.now().UnixMilli()
	if _, err := s.db.Exec(`INSERT INTO move_ops(id,batch_id,kind,state,progress,total,created,updated) VALUES(?,?,?,'running',0,?,?,?)`,
		id, batchID, kind, total, now, now); err != nil {
		return "", err
	}
	s.jobs[id] = true
	s.jobsWG.Add(1)
	go func() {
		defer s.jobsWG.Done()
		if kind == "verify" {
			s.runVerify(id, batchID)
		} else {
			s.runPublish(id, batchID)
		}
	}()
	return id, nil
}

func (s *Sink) finishJob(opID, state, errMsg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.jobs, opID)
	_, _ = s.db.Exec(`UPDATE move_ops SET state=?, error=?, updated=? WHERE id=?`, state, errMsg, s.now().UnixMilli(), opID)
	if state != "done" {
		s.requestSweep()
	}
}

func (s *Sink) jobProgress(opID string, progress int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = s.db.Exec(`UPDATE move_ops SET progress=?, updated=? WHERE id=?`, progress, s.now().UnixMilli(), opID)
}

// gate 检查批次是否允许继续（取消、暂停、授权、目录身份）。
func (s *Sink) gate(batchID string) (batchRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := s.loadBatch(batchID)
	if err != nil {
		return b, err
	}
	if b.Cancel != 0 || b.State == moveproto.StateCancelled {
		return b, ErrState
	}
	if b.PauseUser != 0 || b.State == moveproto.StatePaused {
		return b, ErrState
	}
	if err := s.checkDevice(b.DeviceID); err != nil {
		return b, err
	}
	if _, err := s.deviceDir(b.DeviceID, b.DirID); err != nil {
		return b, err
	}
	return b, nil
}

// runVerify 逐文件从盘重开、流式回读 SHA-256。内存与文件总大小无关。
// 任一文件不符即整批失败，停止自动发布。
func (s *Sink) runVerify(opID, batchID string) {
	fail := func(msg string) { s.finishJob(opID, "failed", msg) }
	type vf struct {
		id, staging, sha string
		size             int64
		state            string
	}
	s.mu.Lock()
	rows, err := s.db.Query(`SELECT file_id,staging,sha256,size,state FROM move_files WHERE batch_id=? ORDER BY ord`, batchID)
	if err != nil {
		s.mu.Unlock()
		fail("状态读取失败")
		return
	}
	list := []vf{}
	for rows.Next() {
		var f vf
		if err := rows.Scan(&f.id, &f.staging, &f.sha, &f.size, &f.state); err != nil {
			rows.Close()
			s.mu.Unlock()
			fail("状态读取失败")
			return
		}
		list = append(list, f)
	}
	rows.Close()
	s.mu.Unlock()
	var progress int64
	for _, f := range list {
		if f.state == moveproto.FileVerified || f.state == moveproto.FilePublished {
			progress += f.size
			s.jobProgress(opID, progress)
			continue
		}
		if f.state != moveproto.FileSealed {
			fail("存在未收齐文件")
			return
		}
		if _, err := s.gate(batchID); err != nil {
			fail("批次已停止")
			return
		}
		sum, err := s.hashFileCtx(s.jobCtx, f.staging, opID, &progress)
		if err != nil {
			fail("回读失败")
			return
		}
		s.mu.Lock()
		if sum != f.sha {
			_, _ = s.db.Exec(`UPDATE move_files SET state=?, error=? WHERE batch_id=? AND file_id=?`,
				moveproto.FileFailed, moveproto.HashMismatch.SafeMessage(), batchID, f.id)
			tx, _ := s.db.Begin()
			if tx != nil {
				_ = s.setBatchStateTx(tx, batchID, moveproto.StateFailed, moveproto.HashMismatch.SafeMessage(), s.now().UnixMilli())
				_ = tx.Commit()
			}
			s.mu.Unlock()
			fail(moveproto.HashMismatch.SafeMessage())
			return
		}
		_, _ = s.db.Exec(`UPDATE move_files SET state=? WHERE batch_id=? AND file_id=?`, moveproto.FileVerified, batchID, f.id)
		s.mu.Unlock()
		s.jobProgress(opID, progress)
	}
	s.finishJob(opID, "done", "")
}

// hashFileCtx 流式回读，支持取消与慢读模拟；进度按块累计。
func (s *Sink) hashFileCtx(ctx context.Context, rel, opID string, progress *int64) (string, error) {
	f, err := s.root.Open(filepath.FromSlash(rel))
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 1<<20)
	var sinceFlush int64
	for {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		s.mu.Lock()
		probe := s.busyProbe
		s.mu.Unlock()
		if probe != nil && probe() {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(250 * time.Millisecond):
				continue
			}
		}
		if s.readDelay > 0 {
			time.Sleep(s.readDelay)
		}
		n, err := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
			*progress += int64(n)
			sinceFlush += int64(n)
			if sinceFlush >= 16<<20 {
				s.jobProgress(opID, *progress)
				sinceFlush = 0
			}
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

// runPublish 逐个无覆盖发布：保护副本 → 不覆盖重命名 → 目录同步 →
// 正式文件完整回读 → 逐文件记账。中途断电按意图与身份对账，不回滚已发布。
func (s *Sink) runPublish(opID, batchID string) {
	fail := func(msg string) { s.finishJob(opID, "failed", msg) }
	b, err := s.gate(batchID)
	if err != nil {
		fail("批次已停止")
		return
	}
	s.mu.Lock()
	tx, err := s.db.Begin()
	if err != nil {
		s.mu.Unlock()
		fail("状态写入失败")
		return
	}
	if b.State != moveproto.StatePublishing {
		if err := s.setBatchStateTx(tx, batchID, moveproto.StatePublishing, "", s.now().UnixMilli()); err != nil {
			tx.Rollback()
			s.mu.Unlock()
			fail("状态写入失败")
			return
		}
	}
	if _, err := tx.Exec(`UPDATE move_files SET publish_intent=1 WHERE batch_id=? AND state=?`, batchID, moveproto.FileVerified); err != nil {
		tx.Rollback()
		s.mu.Unlock()
		fail("状态写入失败")
		return
	}
	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		fail("状态写入失败")
		return
	}
	rows, err := s.db.Query(`SELECT file_id,name,size,sha256,staging FROM move_files WHERE batch_id=? ORDER BY ord`, batchID)
	if err != nil {
		s.mu.Unlock()
		fail("状态读取失败")
		return
	}
	type pf struct {
		id, name, sha, staging string
		size                   int64
	}
	list := []pf{}
	for rows.Next() {
		var f pf
		if err := rows.Scan(&f.id, &f.name, &f.size, &f.sha, &f.staging); err != nil {
			rows.Close()
			s.mu.Unlock()
			fail("状态读取失败")
			return
		}
		list = append(list, f)
	}
	rows.Close()
	s.mu.Unlock()
	var published int64
	for _, f := range list {
		b, err := s.gate(batchID)
		if err != nil {
			fail("批次已停止")
			return
		}
		s.mu.Lock()
		var state string
		err = s.db.QueryRow(`SELECT state FROM move_files WHERE batch_id=? AND file_id=?`, batchID, f.id).Scan(&state)
		s.mu.Unlock()
		if err != nil {
			fail("状态读取失败")
			return
		}
		if state == moveproto.FilePublished {
			published++
			s.jobProgress(opID, published)
			continue
		}
		if state == moveproto.FileConflict || state == moveproto.FileFailed {
			fail("存在冲突或失败文件")
			return
		}
		targetRel := filepath.ToSlash(filepath.Join(b.DirPath, f.name))
		protect := protectRel(batchID, f.id)
		// 发布前再检查目标不存在。
		if _, err := s.root.Lstat(filepath.FromSlash(targetRel)); err == nil {
			s.mu.Lock()
			_, _ = s.db.Exec(`UPDATE move_files SET state=?, error=? WHERE batch_id=? AND file_id=?`,
				moveproto.FileConflict, moveproto.NameConflict.SafeMessage(), batchID, f.id)
			tx, _ := s.db.Begin()
			if tx != nil {
				_ = s.setBatchStateTx(tx, batchID, moveproto.StateFailed, moveproto.NameConflict.SafeMessage(), s.now().UnixMilli())
				_ = tx.Commit()
			}
			s.mu.Unlock()
			fail(moveproto.NameConflict.SafeMessage())
			return
		}
		if s.faultBeforeRename != nil {
			if err := s.faultBeforeRename(); err != nil {
				fail("发布中断")
				return
			}
		}
		// 受保护独立恢复副本：先保留已回读内容，另建发布文件。
		if err := s.ensureProtect(f.staging, protect, f.size, f.sha); err != nil {
			s.failBatch(batchID, err)
			fail("保护副本失败")
			return
		}
		stagingAbs := filepath.Join(s.rootPath, filepath.FromSlash(f.staging))
		targetAbs := filepath.Join(s.rootPath, filepath.FromSlash(targetRel))
		if _, err := s.gate(batchID); err != nil || s.jobCtx.Err() != nil {
			fail("挂载或任务状态已变化")
			return
		}
		if err := s.publishFile(b, f.staging, f.name); err != nil {
			if os.IsExist(err) {
				s.mu.Lock()
				_, _ = s.db.Exec(`UPDATE move_files SET state=?, error=? WHERE batch_id=? AND file_id=?`,
					moveproto.FileConflict, moveproto.NameConflict.SafeMessage(), batchID, f.id)
				tx, _ := s.db.Begin()
				if tx != nil {
					_ = s.setBatchStateTx(tx, batchID, moveproto.StateFailed, moveproto.NameConflict.SafeMessage(), s.now().UnixMilli())
					_ = tx.Commit()
				}
				s.mu.Unlock()
				fail(moveproto.NameConflict.SafeMessage())
				return
			}
			s.failBatch(batchID, ErrSync)
			fail("发布失败")
			return
		}
		if err := syncDir(filepath.Dir(targetAbs)); err != nil {
			s.failBatch(batchID, ErrSync)
			fail("目录同步失败")
			return
		}
		if err := syncDir(filepath.Dir(stagingAbs)); err != nil {
			s.failBatch(batchID, ErrSync)
			fail("目录同步失败")
			return
		}
		if s.faultAfterRename != nil {
			if err := s.faultAfterRename(); err != nil {
				fail("发布中断")
				return
			}
		}
		// 正式名称重开：身份、长度、完整回读。
		ident, err := s.fileIdentityRel(targetRel)
		if err != nil {
			s.failBatch(batchID, ErrSync)
			fail("正式文件身份读取失败")
			return
		}
		li, err := s.root.Lstat(filepath.FromSlash(targetRel))
		if err != nil || !li.Mode().IsRegular() || li.Size() != f.size {
			s.failBatch(batchID, ErrHash)
			fail("正式文件不符")
			return
		}
		sum, err := s.hashRel(targetRel)
		if err != nil || sum != f.sha {
			s.failBatch(batchID, ErrHash)
			fail("正式文件校验失败")
			return
		}
		if s.faultBeforeCommit != nil {
			if err := s.faultBeforeCommit(); err != nil {
				fail("发布中断")
				return
			}
		}
		s.mu.Lock()
		tx, err := s.db.Begin()
		if err != nil {
			s.mu.Unlock()
			fail("记账失败")
			return
		}
		if _, err := tx.Exec(`UPDATE move_files SET state=?, final_identity=?, protect=? WHERE batch_id=? AND file_id=?`,
			moveproto.FilePublished, ident, protect, batchID, f.id); err != nil {
			tx.Rollback()
			s.mu.Unlock()
			fail("记账失败")
			return
		}
		if err := bumpRevisionTx(tx, batchID, s.now().UnixMilli()); err != nil {
			tx.Rollback()
			s.mu.Unlock()
			fail("记账失败")
			return
		}
		if err := tx.Commit(); err != nil {
			s.mu.Unlock()
			fail("记账失败")
			return
		}
		s.mu.Unlock()
		published++
		s.jobProgress(opID, published)
	}
	// 整批提交：全部正式记录持久化后才可出具回执。
	s.mu.Lock()
	tx, err = s.db.Begin()
	if err != nil {
		s.mu.Unlock()
		fail("提交失败")
		return
	}
	if err := s.setBatchStateTx(tx, batchID, moveproto.StateCommitted, "", s.now().UnixMilli()); err != nil {
		tx.Rollback()
		s.mu.Unlock()
		fail("提交失败")
		return
	}
	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		fail("提交失败")
		return
	}
	s.mu.Unlock()
	s.finishJob(opID, "done", "")
}

// ensureProtect 建立或核验受保护独立恢复副本。普通硬链接不算独立副本。
func (s *Sink) ensureProtect(staging, protect string, size int64, sha string) error {
	if li, err := s.root.Lstat(filepath.FromSlash(protect)); err == nil {
		if !li.Mode().IsRegular() || li.Size() != size || s.nlink(protect) > 1 {
			return ErrHash
		}
		sum, err := s.hashRel(protect)
		if err != nil || sum != sha {
			return ErrHash
		}
		return nil
	}
	src, err := s.root.Open(filepath.FromSlash(staging))
	if err != nil {
		return ErrSync
	}
	defer src.Close()
	dst, err := s.root.OpenFile(filepath.FromSlash(protect), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return ErrSync
	}
	buf := make([]byte, 1<<20)
	var written int64
	for {
		if s.jobCtx.Err() != nil {
			dst.Close()
			return ErrSync
		}
		n, err := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				dst.Close()
				return ErrSync
			}
			written += int64(n)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			dst.Close()
			return ErrSync
		}
	}
	if written != size {
		dst.Close()
		return ErrHash
	}
	if err := dst.Sync(); err != nil {
		dst.Close()
		return ErrSync
	}
	dst.Close()
	if err := syncDir(filepath.Join(s.rootPath, filepath.FromSlash(filepath.Dir(protect)))); err != nil {
		return ErrSync
	}
	sum, err := s.hashRel(protect)
	if err != nil || sum != sha {
		return ErrHash
	}
	return nil
}
