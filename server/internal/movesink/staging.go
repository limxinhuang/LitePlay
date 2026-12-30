package movesink

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"time"

	"liteplay/server/internal/moveproto"
)

// 发送端掉线未必会把失败状态送到接收端，按最后一次落盘进度保留断点。
// 已暂停、发布中、待人工复核和已完成批次一律不按年龄清理。
func expiresStaging(state string) bool {
	switch state {
	case moveproto.StateFailed, moveproto.StateTransferring, moveproto.StateQueued, moveproto.StateVerifying:
		return true
	}
	return false
}

// StartStagingMaintenance 在接收助手安装挂载检查后调用一次。启动时也检查旧版本的残留。
func (s *Sink) StartStagingMaintenance() {
	s.jobsWG.Add(1)
	go func() {
		defer s.jobsWG.Done()
		tick := time.NewTicker(10 * time.Minute)
		defer tick.Stop()
		for {
			s.sweepStaging()
			select {
			case <-s.jobCtx.Done():
				return
			case <-s.sweepWake:
			case <-tick.C:
			}
		}
	}()
}

func (s *Sink) requestSweep() {
	select {
	case s.sweepWake <- struct{}{}:
	default:
	}
}

func (s *Sink) sweepStaging() {
	rows, err := s.db.Query(`SELECT id FROM move_batches b WHERE
		(state=? OR (pause_user=0 AND state IN (?,?,?,?) AND updated<=?))
		AND EXISTS(SELECT 1 FROM move_files f WHERE f.batch_id=b.id AND f.state<>? AND f.staging<>'')`,
		moveproto.StateCancelled, moveproto.StateFailed, moveproto.StateQueued, moveproto.StateTransferring,
		moveproto.StateVerifying, s.now().Add(-StagingRetention).UnixMilli(), moveproto.FilePublished)
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if s.jobCtx.Err() != nil {
			return
		}
		// 和分块写入顺序相同，每批释放锁。暂时忙或卷离线时，保留记录下次再试。
		s.writeMu.Lock()
		s.mu.Lock()
		_ = s.cleanupStagingLocked(id, true)
		s.mu.Unlock()
		s.writeMu.Unlock()
	}
}

// CleanupStaging 允许管理员提前清理已失败或已取消的批次，不中断活动传输。
func (s *Sink) CleanupStaging(batchID string) error {
	if !s.writeMu.TryLock() {
		return ErrState
	}
	defer s.writeMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cleanupStagingLocked(batchID, false)
}

// 调用者同时持有 writeMu 和 mu。先持久化终态，再删除，最后更新占用。
// 中途重启仍能从旧账本继续，已发布项和保护副本不属于此清理流程。
func (s *Sink) cleanupStagingLocked(id string, automatic bool) error {
	b, err := s.loadBatch(id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if b.State != moveproto.StateCancelled {
		if b.PauseUser != 0 || !expiresStaging(b.State) {
			return ErrState
		}
		if automatic {
			if b.Updated > s.now().Add(-StagingRetention).UnixMilli() {
				return ErrState
			}
		} else if b.State != moveproto.StateFailed {
			return ErrState
		}
	}
	if !s.writable || b.VolumeID != s.volumeID || (s.mountProbe != nil && !s.mountProbe()) || !s.ownsStaging() {
		return ErrStaging
	}
	if ident, err := s.dirIdentity(b.DirPath); err != nil || ident != b.DirIdent {
		return ErrDirChanged
	}
	var busy bool
	if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM move_ops WHERE batch_id=? AND state='running')`, id).Scan(&busy); err != nil {
		return err
	}
	if busy {
		return ErrState
	}
	m, err := moveproto.ParseManifest(b.Manifest)
	if err != nil || moveproto.DigestBytes(b.Manifest) != b.Digest || m.BatchID != id || m.VolumeID != s.volumeID {
		return ErrManifest
	}
	type item struct {
		fileID, staging string
		size            int64
	}
	var items []item
	for _, f := range m.Files {
		var rel, state string
		if err := s.db.QueryRow(`SELECT staging,state FROM move_files WHERE batch_id=? AND file_id=?`, id, f.FileID).Scan(&rel, &state); err != nil {
			return err
		}
		if state == moveproto.FilePublished || rel == "" {
			continue
		}
		if rel != stagingRel(id, f.FileID) {
			return ErrStaging
		}
		items = append(items, item{f.FileID, rel, f.Size})
	}
	if len(items) == 0 {
		return nil
	}
	if b.State != moveproto.StateCancelled && b.Cancel == 0 {
		// 过期断点禁止再写。失败批次保留原始原因与时间。
		state, msg := b.State, b.Error
		if state != moveproto.StateFailed {
			state, msg = moveproto.StateCancelled, "连续 7 天无进度，暂存已过期，请重新添加文件"
		}
		if _, err := s.db.Exec(`UPDATE move_batches SET state=?,error=?,cancel_intent=1,revision=revision+1 WHERE id=?`, state, msg, id); err != nil {
			return err
		}
	}
	for _, rel := range []string{filepath.Join(StagingName, "b"), filepath.FromSlash(batchDirRel(id))} {
		info, err := s.root.Lstat(rel)
		if os.IsNotExist(err) {
			break
		}
		if err != nil || !info.IsDir() {
			return ErrStaging
		}
	}
	for _, f := range items {
		name := filepath.FromSlash(f.staging)
		info, err := s.root.Lstat(name)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > f.size || s.nlink(f.staging) != 1 {
			return ErrStaging
		}
		if err := s.root.Remove(name); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	// 只移除空目录。任何未登记文件、链接和保护副本都保留。
	_ = s.root.Remove(filepath.FromSlash(batchDirRel(id)))
	if info, err := s.root.Lstat(filepath.Join(StagingName, "p")); err == nil && info.IsDir() {
		dir := filepath.FromSlash(protectDirRel(id))
		if info, err := s.root.Lstat(dir); err == nil && info.IsDir() {
			_ = s.root.Remove(dir)
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, f := range items {
		if _, err = tx.Exec(`UPDATE move_files SET staging='' WHERE batch_id=? AND file_id=?`, id, f.fileID); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(`UPDATE move_batches SET reserved=0 WHERE id=?`, id); err != nil {
		return err
	}
	return tx.Commit()
}
