package movesink

import (
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"

	"liteplay/server/internal/moveproto"
)

// ChunkHeader 是 PUT /chunk 的元数据。正文为原始二进制。
type ChunkHeader struct {
	BatchID string
	FileID  string
	Epoch   string
	Offset  int64
	Length  int64
	SHA256  string
}

// ChunkResult 是分块回执。DurableOffset 是服务端权威持久化边界。
type ChunkResult struct {
	DurableOffset int64  `json:"durableOffset"`
	Digest        string `json:"digest"`
	Replay        bool   `json:"replay"`
}

// nlink 是硬链接数助手（平台实现）。
func (s *Sink) nlink(rel string) int64 { return nlinkOf(s.root, rel) }

// Chunk 接收一个分块。先验证归属、状态、偏移与额度，再读满校验，
// 写入暂存已确认边界并同步，提交检查点后才返回 durableOffset。
// 重放：偏移落在已确认区且块身份一致返回原结果；部分重叠、内容不同、
// 越界、跳写全部拒绝。失败块不推进。
func (s *Sink) Chunk(deviceID string, h ChunkHeader, body io.Reader) (ChunkResult, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var res ChunkResult
	if h.Length <= 0 || h.Length > moveproto.MaxChunk || h.Offset < 0 {
		return res, ErrInvalid
	}
	if _, err := hex.DecodeString(h.SHA256); err != nil || len(h.SHA256) != 64 {
		return res, ErrInvalid
	}
	month := monthKey(s.now()) // 按块开始时间归属月份
	s.mu.Lock()
	if err := s.checkDevice(deviceID); err != nil {
		s.mu.Unlock()
		return res, err
	}
	b, err := s.loadBatch(h.BatchID)
	if errors.Is(err, sql.ErrNoRows) {
		s.mu.Unlock()
		return res, ErrNotFound
	}
	if err != nil {
		s.mu.Unlock()
		return res, err
	}
	if b.DeviceID != deviceID {
		s.mu.Unlock()
		return res, ErrNotFound
	}
	if b.Cancel != 0 || b.State == moveproto.StateCancelled {
		s.mu.Unlock()
		return res, ErrState
	}
	if b.PauseUser != 0 || b.State == moveproto.StatePaused {
		s.mu.Unlock()
		return res, ErrState
	}
	if b.State != moveproto.StateQueued && b.State != moveproto.StateTransferring {
		s.mu.Unlock()
		return res, ErrState
	}
	if h.Epoch != s.epoch || h.Epoch != b.Epoch {
		s.mu.Unlock()
		return res, ErrVolumeChanged
	}
	var fSize, durable int64
	var fState, staging string
	err = s.db.QueryRow(`SELECT size,durable,state,staging FROM move_files WHERE batch_id=? AND file_id=?`, h.BatchID, h.FileID).
		Scan(&fSize, &durable, &fState, &staging)
	if errors.Is(err, sql.ErrNoRows) {
		s.mu.Unlock()
		return res, ErrNotFound
	}
	if err != nil {
		s.mu.Unlock()
		return res, err
	}
	if fState == moveproto.FileSealed || fState == moveproto.FileVerified || fState == moveproto.FilePublished {
		s.mu.Unlock()
		return res, ErrState
	}
	if h.Offset > durable || h.Offset+h.Length > fSize || h.Offset+h.Length < h.Offset {
		s.mu.Unlock()
		return res, ErrOffset
	}
	replay := false
	if h.Offset < durable {
		var recLen int64
		var recDigest string
		err := s.db.QueryRow(`SELECT length,digest FROM move_chunks WHERE batch_id=? AND file_id=? AND offset=?`,
			h.BatchID, h.FileID, h.Offset).Scan(&recLen, &recDigest)
		if err != nil || recLen != h.Length || recDigest != h.SHA256 || h.Offset+h.Length > durable {
			s.mu.Unlock()
			return res, ErrOffset
		}
		replay = true
	}
	// 播放优先：下一块开始前检查活跃流。
	if s.busyProbe != nil && s.busyProbe() {
		s.mu.Unlock()
		return res, ErrPlayback
	}
	tx, err := s.db.Begin()
	if err != nil {
		s.mu.Unlock()
		return res, err
	}
	if err := s.quotaReserveTx(tx, month, h.Length); err != nil {
		tx.Rollback()
		s.mu.Unlock()
		return res, err
	}
	if b.State == moveproto.StateQueued {
		if _, err := tx.Exec(`UPDATE move_batches SET state=? WHERE id=?`, moveproto.StateTransferring, h.BatchID); err != nil {
			tx.Rollback()
			s.mu.Unlock()
			return res, err
		}
	}
	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return res, err
	}
	s.mu.Unlock()

	// 读满本块（限制长度，拒绝超长正文）。
	buf := make([]byte, h.Length)
	if n, err := io.ReadFull(body, buf); err != nil {
		s.settleQuota(month, h.Length, int64(n))
		// 头部已通过校验，正文截断或读超时并非参数错误。未写入的块可从断点重试。
		return res, io.ErrUnexpectedEOF
	}
	var extra [1]byte
	if n, _ := body.Read(extra[:]); n > 0 {
		s.settleQuota(month, h.Length, h.Length)
		return res, ErrInvalid
	}
	sum := sha256.Sum256(buf)
	if subtle.ConstantTimeCompare(sum[:], mustHex(h.SHA256)) != 1 {
		s.settleQuota(month, h.Length, h.Length)
		return res, ErrHash
	}
	if !replay {
		if err := s.writeChunk(staging, h.Offset, buf); err != nil {
			s.settleQuota(month, h.Length, h.Length)
			// 瞬时写入失败不终态化批次：durable 不推进，
			// 重启对账回退多余尾部，发送端从权威偏移重试。
			return res, err
		}
	}
	// 检查点：块索引 + 持久化边界 + 额度核销同事务提交。
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkDevice(deviceID); err != nil {
		s.settleQuotaLocked(month, h.Length, h.Length)
		return res, err
	}
	b2, err := s.loadBatch(h.BatchID)
	if err != nil {
		return res, err
	}
	if b2.Cancel != 0 || b2.State == moveproto.StateCancelled || b2.PauseUser != 0 {
		s.settleQuotaLocked(month, h.Length, h.Length)
		return res, ErrState
	}
	tx, err = s.db.Begin()
	if err != nil {
		return res, err
	}
	defer tx.Rollback()
	if !replay {
		if _, err := tx.Exec(`INSERT INTO move_chunks(batch_id,file_id,offset,length,digest) VALUES(?,?,?,?,?)`,
			h.BatchID, h.FileID, h.Offset, h.Length, h.SHA256); err != nil {
			return res, err
		}
		if _, err := tx.Exec(`UPDATE move_files SET durable=?, state=? WHERE batch_id=? AND file_id=?`,
			h.Offset+h.Length, moveproto.FileReceiving, h.BatchID, h.FileID); err != nil {
			return res, err
		}
		// 已落盘暂存不再重复预留：预留随持久化边界下降。
		if _, err := tx.Exec(`UPDATE move_batches SET reserved=reserved-? WHERE id=? AND reserved>=?`,
			h.Length, h.BatchID, h.Length); err != nil {
			return res, err
		}
	}
	if err := s.quotaSettleTx(tx, month, h.Length, h.Length); err != nil {
		return res, err
	}
	if err := bumpRevisionTx(tx, h.BatchID, s.now().UnixMilli()); err != nil {
		return res, err
	}
	if err := tx.Commit(); err != nil {
		return res, ErrSync
	}
	res = ChunkResult{DurableOffset: h.Offset + h.Length, Digest: h.SHA256, Replay: replay}
	if replay {
		res.DurableOffset = durable
	}
	return res, nil
}

func mustHex(s string) []byte {
	b, _ := hex.DecodeString(s)
	return b
}

// writeChunk 在暂存文件已确认边界写入并同步。短写与错误都返回失败。
func (s *Sink) writeChunk(staging string, offset int64, buf []byte) error {
	f, err := s.root.OpenFile(filepath.FromSlash(staging), os.O_WRONLY, 0)
	if err != nil {
		return ErrSync
	}
	defer f.Close()
	n, err := f.WriteAt(buf, offset)
	if err != nil || n != len(buf) {
		return ErrSync
	}
	if err := f.Sync(); err != nil {
		return ErrSync
	}
	if s.faultAfterWrite != nil {
		return s.faultAfterWrite()
	}
	return nil
}

func (s *Sink) settleQuota(month string, reserve, actual int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settleQuotaLocked(month, reserve, actual)
}

func (s *Sink) settleQuotaLocked(month string, reserve, actual int64) {
	tx, err := s.db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	_ = s.quotaSettleTx(tx, month, reserve, actual)
	_ = tx.Commit()
}
