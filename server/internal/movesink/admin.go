package movesink

import (
	"database/sql"
	"errors"
	"path/filepath"

	"liteplay/server/internal/moveproto"
)

// AdminBatch 是管理页接收队列的批次聚合。默认不含片名与目录路径，
// 已登录管理员按需展开 AdminBatchDetail。不含任何凭据与 Windows 路径。
type AdminBatch struct {
	ID             string                   `json:"id"`
	DeviceAlias    string                   `json:"deviceAlias"`
	Mode           string                   `json:"mode"`
	State          string                   `json:"state"`
	Files          int                      `json:"files"`
	Published      int                      `json:"published"`
	TotalBytes     int64                    `json:"totalBytes"`
	DurableBytes   int64                    `json:"durableBytes"`
	StagingBytes   int64                    `json:"stagingBytes"`
	StagingExpires int64                    `json:"stagingExpires,omitempty"`
	ProtectBytes   int64                    `json:"protectBytes"`
	Created        int64                    `json:"created"`
	Updated        int64                    `json:"updated"`
	VolumeID       string                   `json:"volumeId"`
	Error          string                   `json:"error"`
	Cleanup        moveproto.CleanupSummary `json:"cleanup"`
}

// AdminFile 是展开后的单文件进度（叶文件名，无源路径）。
type AdminFile struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Durable int64  `json:"durable"`
	State   string `json:"state"`
}

// AdminBatchDetail 是管理员主动展开的本地详情：相对目录与文件清单。
// DirPath 相对共享根（斜杠分隔），不暴露 Linux 系统路径。
type AdminBatchDetail struct {
	ID      string      `json:"id"`
	DirPath string      `json:"dirPath"`
	Files   []AdminFile `json:"files"`
}

// StagingUsage 跨全部批次汇总未发布暂存，不把历史传输量或保护副本计入。
func (s *Sink) StagingUsage() (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var total int64
	err := s.db.QueryRow(`SELECT coalesce(sum(durable),0) FROM move_files WHERE staging<>'' AND state<>?`, moveproto.FilePublished).Scan(&total)
	return total, err
}

// AdminBatches 返回最近批次的聚合进度（最多 100 条）。
// 暂存占用按未发布文件的已持久化字节估算；保护占用按已清理且
// 未释放保护副本的文件长度合计。两者都只统计本助手归属可证的记录。
func (s *Sink) AdminBatches() ([]AdminBatch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`
		SELECT b.id, coalesce(d.alias,''), b.mode, b.state, b.created, b.updated, b.volume_id, b.error,
		 (SELECT count(*) FROM move_files f WHERE f.batch_id=b.id),
		 (SELECT count(*) FROM move_files f WHERE f.batch_id=b.id AND f.state=?),
		 (SELECT coalesce(sum(f.size),0) FROM move_files f WHERE f.batch_id=b.id),
		 (SELECT coalesce(sum(f.durable),0) FROM move_files f WHERE f.batch_id=b.id),
		 (SELECT coalesce(sum(f.durable),0) FROM move_files f WHERE f.batch_id=b.id AND f.state<>? AND f.staging<>''),
		 (SELECT coalesce(sum(f.size),0) FROM move_files f
		   JOIN move_cleanups c ON c.batch_id=f.batch_id AND c.file_id=f.file_id
		   WHERE f.batch_id=b.id AND c.result=? AND c.protect_released=0)
		FROM move_batches b LEFT JOIN move_devices d ON d.id=b.device_id
		ORDER BY b.created DESC LIMIT 100`,
		moveproto.FilePublished, moveproto.FilePublished, moveproto.CleanupDeleted)
	if err != nil {
		return nil, err
	}
	list := []AdminBatch{}
	for rows.Next() {
		var b AdminBatch
		if err := rows.Scan(&b.ID, &b.DeviceAlias, &b.Mode, &b.State, &b.Created, &b.Updated, &b.VolumeID, &b.Error,
			&b.Files, &b.Published, &b.TotalBytes, &b.DurableBytes, &b.StagingBytes, &b.ProtectBytes); err != nil {
			rows.Close()
			return nil, err
		}
		if b.StagingBytes > 0 && expiresStaging(b.State) {
			b.StagingExpires = b.Updated + StagingRetention.Milliseconds()
		}
		list = append(list, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// 单连接池：先关闭行集再逐批统计清理计数，避免嵌套查询占满连接。
	for i := range list {
		sum, err := s.cleanupSummaryLocked(list[i].ID)
		if err != nil {
			return nil, err
		}
		list[i].Cleanup = sum
	}
	return list, nil
}

// AdminBatchDetail 展开单批次的相对目录与文件进度。
func (s *Sink) AdminBatchDetail(batchID string) (AdminBatchDetail, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := AdminBatchDetail{ID: batchID, Files: []AdminFile{}}
	var dirPath string
	err := s.db.QueryRow(`SELECT dir_path FROM move_batches WHERE id=?`, batchID).Scan(&dirPath)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	if err != nil {
		return d, err
	}
	d.DirPath = filepath.ToSlash(dirPath)
	rows, err := s.db.Query(`SELECT name,size,durable,state FROM move_files WHERE batch_id=? ORDER BY ord`, batchID)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		var f AdminFile
		if err := rows.Scan(&f.Name, &f.Size, &f.Durable, &f.State); err != nil {
			return d, err
		}
		d.Files = append(d.Files, f)
	}
	return d, rows.Err()
}
