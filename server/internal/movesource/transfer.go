package movesource

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"liteplay/server/internal/moveproto"
)

// SourceFile 是选定的本机源文件。路径与身份快照只留在本机，
// 不进入清单、日志或网络请求。Identity 仅搬移模式冻结时填充。
type SourceFile struct {
	Path     string `json:"path"`
	Name     string `json:"name"`
	FileID   string `json:"fileId"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
	ModTime  int64  `json:"modTime"`
	Identity string `json:"identity,omitempty"`
}

// Task 是持久化的任务（不含凭据）。Mode 在冻结时确定：copy 或 move。
type Task struct {
	BatchID   string       `json:"batchId"`
	DirID     string       `json:"dirId"`
	Mode      string       `json:"mode"`
	Files     []SourceFile `json:"files"`
	Manifest  []byte       `json:"manifest"`
	Digest    string       `json:"digest"`
	Created   int64        `json:"created"`
	Cancelled bool         `json:"cancelled,omitempty"` // 仅记录接收端已确认的取消，不参与清单
}

// RunOptions 控制传输节奏。测试可缩短退避。
type RunOptions struct {
	ChunkBytes  int
	MaxMbps     int // 0 表示用能力响应公布的上限
	BackoffBase time.Duration
	PollEvery   time.Duration
	Progress    func(file string, done, total int64)
}

func (o RunOptions) withDefaults() RunOptions {
	if o.ChunkBytes <= 0 {
		o.ChunkBytes = moveproto.DefaultChunk
	}
	if o.ChunkBytes < moveproto.MinChunk {
		o.ChunkBytes = moveproto.MinChunk
	}
	if o.ChunkBytes > moveproto.MaxChunk {
		o.ChunkBytes = moveproto.MaxChunk
	}
	if o.BackoffBase <= 0 {
		o.BackoffBase = 2 * time.Second
	}
	if o.PollEvery <= 0 {
		o.PollEvery = 500 * time.Millisecond
	}
	return o
}

// Prepare 校验并哈希本机源文件，冻结仅复制清单。拒绝零字节、非视频、
// 非常规文件与批内重名；哈希期间文件变化视为源已变化。
func (e *Engine) Prepare(paths []string, dirID string) (*Task, error) {
	return e.prepare(paths, dirID, "copy")
}

// PrepareMove 冻结搬移清单。模式在冻结时确定；改为搬移或改回仅复制
// 都必须新建批次并重新确认，旧授权不覆盖新清单（D04）。
func (e *Engine) PrepareMove(paths []string, dirID string) (*Task, error) {
	return e.prepare(paths, dirID, "move")
}

func (e *Engine) prepare(paths []string, dirID, mode string) (*Task, error) {
	if len(paths) == 0 || len(paths) > moveproto.MaxBatchFiles {
		return nil, errors.New("文件数量需在 1 至 100 之间")
	}
	if mode != "copy" && mode != "move" {
		return nil, errors.New("模式不合法")
	}
	caps, err := e.Capabilities()
	if err != nil {
		return nil, err
	}
	if mode == "move" && !caps.CanMove {
		return nil, &Error{Code: moveproto.Denied, Message: "目标保护不可用，当前仅支持复制"}
	}
	return asSource(e, func() (*Task, error) {
		task := &Task{BatchID: randomRequestID(), DirID: dirID, Mode: mode, Created: e.now().UnixMilli()}
		seen := map[string]bool{}
		m := moveproto.Manifest{Protocol: moveproto.Version, BatchID: task.BatchID, DirID: dirID, Files: []moveproto.ManifestFile{}}
		for i, p := range paths {
			li, err := os.Lstat(p)
			if err != nil || !li.Mode().IsRegular() {
				return nil, fmt.Errorf("第 %d 个文件不是常规文件", i+1)
			}
			name := filepath.Base(p)
			if !moveproto.ValidName(name) || !moveproto.IsVideoName(name) {
				return nil, fmt.Errorf("第 %d 个文件名或类型不支持", i+1)
			}
			if li.Size() <= 0 {
				return nil, fmt.Errorf("第 %d 个文件为零字节", i+1)
			}
			key := moveproto.FoldName(name)
			if seen[key] {
				return nil, errors.New("批内存在重名文件")
			}
			seen[key] = true
			var sum string
			var modTime int64
			var identity string
			if mode == "move" {
				// 搬移冻结需要对象级身份快照（卷/对象 ID/父目录/链接/数据流）。
				id, s, err := snapshotAndHash(context.Background(), p)
				if err != nil {
					return nil, fmt.Errorf("第 %d 个文件无法冻结搬移身份：%w", i+1, err)
				}
				sum, modTime, identity = s, id.ModTime, id.String()
			} else {
				var err error
				sum, modTime, err = hashSource(p, li)
				if err != nil {
					return nil, err
				}
			}
			fileID := randomRequestID()
			task.Files = append(task.Files, SourceFile{Path: p, Name: name, FileID: fileID, Size: li.Size(), SHA256: sum, ModTime: modTime, Identity: identity})
			m.Files = append(m.Files, moveproto.ManifestFile{FileID: fileID, Name: name, Size: li.Size(), SHA256: sum, Order: i})
		}
		// VolumeID 由能力响应填充。
		m.VolumeID = caps.VolumeID
		raw, err := m.CanonicalBytes()
		if err != nil {
			return nil, err
		}
		digest, err := m.Digest()
		if err != nil {
			return nil, err
		}
		task.Manifest = raw
		task.Digest = digest
		return task, nil
	})
}

// hashSource 流式哈希并核对哈希前后身份，捕捉仍在增长或被替换的文件。
func hashSource(path string, before os.FileInfo) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, errors.New("源文件无法读取")
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 1<<20)
	for {
		n, err := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", 0, errors.New("源文件读取失败")
		}
	}
	after, err := os.Lstat(path)
	if err != nil || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return "", 0, &Error{Code: moveproto.SourceChanged, Message: moveproto.SourceChanged.SafeMessage()}
	}
	return hex.EncodeToString(h.Sum(nil)), before.ModTime().UnixNano(), nil
}

// SaveTask 持久化任务（本机私有，不含凭据）。
func (e *Engine) SaveTask(t *Task) error {
	data, err := json.Marshal(t)
	if err != nil {
		return err
	}
	return writePrivate(e.path("task-"+t.BatchID+".json"), data)
}

// LoadTask 读取已保存任务。
func (e *Engine) LoadTask(batchID string) (*Task, error) {
	if batchID == "" || filepath.Base(batchID) != batchID || strings.ContainsAny(batchID, `/\:`) {
		return nil, errors.New("任务编号无效")
	}
	raw, err := os.ReadFile(e.path("task-" + batchID + ".json"))
	if err != nil {
		return nil, errors.New("任务不存在")
	}
	var t Task
	if json.Unmarshal(raw, &t) != nil || t.BatchID != batchID {
		return nil, errors.New("任务记录损坏")
	}
	return &t, nil
}

// Submit 预检并提交冻结清单。仅同批同摘要同模式可重放。
func (e *Engine) Submit(t *Task) error {
	files := make([]moveproto.ManifestFile, 0, len(t.Files))
	for i, f := range t.Files {
		files = append(files, moveproto.ManifestFile{Name: f.Name, Size: f.Size, Order: i})
	}
	var pf struct {
		Code      string              `json:"code"`
		Preflight moveproto.Preflight `json:"preflight"`
		Message   string              `json:"message"`
	}
	req := map[string]any{"protocol": moveproto.Version, "requestId": randomRequestID(),
		"dirId": t.DirID, "files": files, "mode": t.Mode}
	if err := e.call("/preflight", req, &pf, true); err != nil {
		return err
	}
	if pf.Code != string(moveproto.OK) {
		return &Error{Code: moveproto.Code(pf.Code), Message: pf.Message}
	}
	var resp struct {
		Code   string                `json:"code"`
		Status moveproto.BatchStatus `json:"status"`
	}
	req = map[string]any{"protocol": moveproto.Version, "requestId": randomRequestID(),
		"dirId": t.DirID, "manifest": base64.StdEncoding.EncodeToString(t.Manifest),
		"digest": t.Digest, "preflightId": pf.Preflight.PreflightID, "mode": t.Mode}
	if err := e.call("/batches", req, &resp, true); err != nil {
		return err
	}
	if resp.Code != string(moveproto.OK) {
		return &Error{Code: moveproto.Code(resp.Code), Message: moveproto.Code(resp.Code).SafeMessage()}
	}
	return nil
}

// BatchStatus 查询本人批次权威状态。
func (e *Engine) BatchStatus(batchID string) (moveproto.BatchStatus, error) {
	var resp struct {
		Code   string                `json:"code"`
		Status moveproto.BatchStatus `json:"status"`
	}
	req := map[string]any{"protocol": moveproto.Version, "requestId": randomRequestID(), "batchId": batchID}
	var st moveproto.BatchStatus
	if err := e.call("/status", req, &resp, true); err != nil {
		return st, err
	}
	return resp.Status, nil
}

// Pause/Resume/Cancel 任务管理。停点为分块或单文件提交边界。
func (e *Engine) Pause(batchID string, revision int64) error {
	return e.taskOp("/pause", batchID, revision)
}
func (e *Engine) Resume(batchID string, revision int64) error {
	return e.taskOp("/resume", batchID, revision)
}
func (e *Engine) Cancel(batchID string, revision int64) error {
	return e.taskOp("/cancel", batchID, revision)
}

func (e *Engine) taskOp(path, batchID string, revision int64) error {
	req := map[string]any{"protocol": moveproto.Version, "requestId": randomRequestID(),
		"batchId": batchID, "revision": revision}
	var resp struct {
		Code string `json:"code"`
	}
	if err := e.call(path, req, &resp, true); err != nil {
		return err
	}
	if resp.Code != string(moveproto.OK) {
		return &Error{Code: moveproto.Code(resp.Code), Message: moveproto.Code(resp.Code).SafeMessage()}
	}
	return nil
}

// PutChunk 发送一个原始二进制分块。
func (e *Engine) PutChunk(batchID, fileID, epoch string, offset int64, data []byte, digest string) (int64, error) {
	client, base, err := e.client()
	if err != nil {
		return 0, err
	}
	token, err := e.token()
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequest("PUT", base+moveproto.Root+"/chunk", bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set(moveproto.HeaderBatch, batchID)
	req.Header.Set(moveproto.HeaderFile, fileID)
	req.Header.Set(moveproto.HeaderEpoch, epoch)
	req.Header.Set(moveproto.HeaderOffset, fmt.Sprintf("%d", offset))
	req.Header.Set(moveproto.HeaderLength, fmt.Sprintf("%d", len(data)))
	req.Header.Set(moveproto.HeaderSHA256, digest)
	// 先让接收方检查播放优先、额度和偏移，再发大块数据。
	req.Header.Set("Expect", "100-continue")
	req.ContentLength = int64(len(data))
	resp, err := client.Do(req)
	if err != nil {
		return 0, &Error{Code: moveproto.Retryable, Message: "网络不可用，请先查询状态再重试"}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, moveproto.MaxControlBytes))
	if err != nil {
		return 0, &Error{Code: moveproto.Retryable, Message: moveproto.Retryable.SafeMessage()}
	}
	if resp.StatusCode >= 400 {
		var env moveproto.Envelope
		_ = json.Unmarshal(raw, &env)
		code := env.Code
		if code == "" {
			code = moveproto.Retryable
		}
		return 0, &Error{Code: code, Status: resp.StatusCode, Message: env.Message, RetryAfterMs: env.RetryAfterMs}
	}
	var out struct {
		Code          string `json:"code"`
		DurableOffset int64  `json:"durableOffset"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return 0, err
	}
	return out.DurableOffset, nil
}

// CleanupCheck 查询单文件在线清理许可。核验用短请求启动、状态轮询；
// 许可只绑定本次挑战与当前身份，不含任何路径。
func (e *Engine) CleanupCheck(batchID, receiptID, fileID, challenge, expectedIdentity string) (moveproto.CleanupCheckResult, error) {
	var resp struct {
		Code    string                       `json:"code"`
		Cleanup moveproto.CleanupCheckResult `json:"cleanup"`
		Message string                       `json:"message"`
	}
	req := map[string]any{"protocol": moveproto.Version, "requestId": randomRequestID(),
		"batchId": batchID, "receiptId": receiptID, "fileId": fileID,
		"challenge": challenge, "expectedIdentity": expectedIdentity}
	if err := e.call("/cleanup-check", req, &resp, true); err != nil {
		return moveproto.CleanupCheckResult{}, err
	}
	if resp.Code != string(moveproto.OK) {
		return moveproto.CleanupCheckResult{}, &Error{Code: moveproto.Code(resp.Code), Message: resp.Message}
	}
	return resp.Cleanup, nil
}

// CleanupResult 上报清理结果。仅作对账；源清理事实以本机账本为准。
func (e *Engine) CleanupResult(batchID, fileID, actionID, result string) (moveproto.CleanupSummary, error) {
	var resp struct {
		Code    string                   `json:"code"`
		Cleanup moveproto.CleanupSummary `json:"cleanup"`
		Message string                   `json:"message"`
	}
	req := map[string]any{"protocol": moveproto.Version, "requestId": randomRequestID(),
		"batchId": batchID, "fileId": fileID, "actionId": actionID, "result": result}
	if err := e.call("/cleanup-result", req, &resp, true); err != nil {
		return moveproto.CleanupSummary{}, err
	}
	if resp.Code != string(moveproto.OK) {
		return moveproto.CleanupSummary{}, &Error{Code: moveproto.Code(resp.Code), Message: resp.Message}
	}
	return resp.Cleanup, nil
}

// FreshReceipt 主动经已验证端点查询绑定新挑战的整批凭据并逐项核对。
func (e *Engine) FreshReceipt(t *Task, caps moveproto.Capabilities) (*moveproto.Receipt, error) {
	var challengeBytes [16]byte
	rand.Read(challengeBytes[:])
	challenge := hex.EncodeToString(challengeBytes[:])
	var recResp struct {
		Code    string            `json:"code"`
		Receipt moveproto.Receipt `json:"receipt"`
	}
	req := map[string]any{"protocol": moveproto.Version, "requestId": randomRequestID(),
		"batchId": t.BatchID, "digest": t.Digest, "challenge": challenge}
	if err := e.call("/receipt", req, &recResp, true); err != nil {
		return nil, err
	}
	if err := verifyReceipt(&recResp.Receipt, t, challenge, caps); err != nil {
		return nil, err
	}
	return &recResp.Receipt, nil
}

// Run 执行传输：按文件顺序分块上传（只信服务端 durableOffset），
// 收齐后等待目标盘回读，发布，最后主动查询并逐项核对整批回执。
// 网络失败先查状态再续传；退避带抖动，不忙循环。
// Run 本身不删除任何源文件；搬移模式的清理由独立删除闸门执行。
func (e *Engine) Run(ctx context.Context, t *Task, opts RunOptions) (*moveproto.Receipt, error) {
	opts = opts.withDefaults()
	caps, err := e.Capabilities()
	if err != nil {
		return nil, err
	}
	if !caps.CanCopy {
		return nil, &Error{Code: moveproto.Denied, Message: "目标当前不可写"}
	}
	mbps := opts.MaxMbps
	if mbps <= 0 || (caps.MaxMbps > 0 && mbps > caps.MaxMbps) {
		mbps = caps.MaxMbps
	}
	chunk := opts.ChunkBytes
	if chunk > caps.Limits.ChunkBytes {
		chunk = caps.Limits.ChunkBytes
	}
	for i := range t.Files {
		f := &t.Files[i]
		if err := e.uploadFile(ctx, t, f, caps.MountEpoch, chunk, mbps, opts); err != nil {
			return nil, err
		}
		var sealResp struct {
			Code string `json:"code"`
		}
		req := map[string]any{"protocol": moveproto.Version, "requestId": randomRequestID(),
			"batchId": t.BatchID, "fileId": f.FileID, "size": f.Size, "sha256": f.SHA256}
		if err := e.call("/seal", req, &sealResp, true); err != nil {
			return nil, err
		}
	}
	// 等待回读完成。
	for {
		st, err := e.BatchStatus(t.BatchID)
		if err != nil {
			return nil, err
		}
		switch st.State {
		case moveproto.StateCancelled:
			return nil, &Error{Code: moveproto.Denied, Message: "任务已取消"}
		case moveproto.StateFailed, moveproto.StateReview:
			return nil, &Error{Code: moveproto.Retryable, Message: st.Error}
		}
		allVerified := true
		for _, f := range st.Files {
			if f.State != moveproto.FileVerified && f.State != moveproto.FilePublished {
				allVerified = false
			}
			if f.State == moveproto.FileFailed || f.State == moveproto.FileConflict {
				return nil, &Error{Code: moveproto.HashMismatch, Message: f.Error}
			}
		}
		if allVerified {
			break
		}
		if err := sleepCtx(ctx, opts.PollEvery); err != nil {
			return nil, err
		}
	}
	// 发布。
	st, err := e.BatchStatus(t.BatchID)
	if err != nil {
		return nil, err
	}
	var pubResp struct {
		Code string `json:"code"`
		OpID string `json:"opId"`
	}
	req := map[string]any{"protocol": moveproto.Version, "requestId": randomRequestID(),
		"batchId": t.BatchID, "digest": t.Digest, "revision": st.Revision}
	if err := e.call("/publish", req, &pubResp, true); err != nil {
		return nil, err
	}
	for {
		st, err := e.BatchStatus(t.BatchID)
		if err != nil {
			return nil, err
		}
		if st.State == moveproto.StateCommitted {
			break
		}
		if st.State == moveproto.StateFailed || st.State == moveproto.StateCancelled || st.State == moveproto.StateReview {
			return nil, &Error{Code: moveproto.Retryable, Message: st.Error}
		}
		if err := sleepCtx(ctx, opts.PollEvery); err != nil {
			return nil, err
		}
	}
	// 新鲜回执：一次性挑战，逐项核对。
	return e.FreshReceipt(t, caps)
}

// uploadFile 从服务端 durableOffset 续传单个文件。网络失败先查状态，
// 重验源身份后从权威偏移继续；退避带抖动，不忙循环。
func (e *Engine) uploadFile(ctx context.Context, t *Task, f *SourceFile, epoch string, chunk, mbps int, opts RunOptions) error {
	backoff := opts.BackoffBase
	var lastOffset int64 = -1
	var invalidRetries, statusRetries int
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		st, err := e.BatchStatus(t.BatchID)
		if err != nil {
			var pe *Error
			if errors.As(err, &pe) && pe.Code == moveproto.Retryable && statusRetries < 3 {
				statusRetries++
				if err := sleepCtx(ctx, backoff); err != nil {
					return err
				}
				backoff = nextBackoff(backoff)
				continue
			}
			return err
		}
		statusRetries = 0
		var cur *moveproto.FileStatus
		for i := range st.Files {
			if st.Files[i].FileID == f.FileID {
				cur = &st.Files[i]
			}
		}
		if cur == nil {
			return &Error{Code: moveproto.Invalid, Message: "批次中无此文件"}
		}
		if cur.State == moveproto.FileSealed || cur.State == moveproto.FileVerified || cur.State == moveproto.FilePublished {
			return nil
		}
		if cur.State == moveproto.FileFailed || cur.State == moveproto.FileConflict {
			return &Error{Code: moveproto.HashMismatch, Message: cur.Error}
		}
		if st.State == moveproto.StatePaused {
			return &Error{Code: moveproto.Busy, Message: "任务已暂停"}
		}
		if st.State == moveproto.StateCancelled || st.State == moveproto.StateFailed || st.State == moveproto.StateReview {
			return &Error{Code: moveproto.Denied, Message: st.Error}
		}
		// 续传前重验源身份：不得换成同路径的新文件续写。
		li, err := asSource(e, func() (os.FileInfo, error) { return os.Lstat(f.Path) })
		if err != nil || !li.Mode().IsRegular() || li.Size() != f.Size || li.ModTime().UnixNano() != f.ModTime {
			return &Error{Code: moveproto.SourceChanged, Message: moveproto.SourceChanged.SafeMessage()}
		}
		offset, err := e.uploadFrom(ctx, t, f, epoch, cur.DurableOffset, chunk, mbps, opts)
		if err == nil {
			return nil
		}
		if offset > lastOffset {
			lastOffset = offset
			invalidRetries = 0
			backoff = opts.BackoffBase
		}
		var pe *Error
		if errors.As(err, &pe) {
			switch pe.Code {
			case moveproto.Revoked, moveproto.AuthExpired, moveproto.PinChanged, moveproto.Denied,
				moveproto.VolumeChanged, moveproto.DirChanged, moveproto.SourceChanged, moveproto.ManifestConflict,
				moveproto.HashMismatch, moveproto.Quota:
				return err
			case moveproto.Invalid:
				// 旧接收端把短读也编码为 HTTP 400 INVALID。只兼容分块上传，
				// 每次回到循环顶部重查已落盘位置，不重放控制请求或 404。
				if pe.Status != http.StatusBadRequest {
					return err
				}
				if invalidRetries >= 3 {
					return &Error{Code: pe.Code, Status: pe.Status, Message: "接收端连续拒绝数据块，请检查网络后点击继续"}
				}
				invalidRetries++
				fallthrough
			case moveproto.PlaybackBusy, moveproto.Busy, moveproto.Retryable, moveproto.OffsetConflict:
				wait := backoff
				if pe.RetryAfterMs > 0 {
					wait = time.Duration(pe.RetryAfterMs) * time.Millisecond
				}
				if err := sleepCtx(ctx, wait); err != nil {
					return err
				}
				backoff = nextBackoff(backoff)
				continue
			}
		}
		return err
	}
}

// uploadFrom 从指定偏移发送剩余块。只以服务端 durableOffset 推进。
func (e *Engine) uploadFrom(ctx context.Context, t *Task, f *SourceFile, epoch string, offset int64, chunk, mbps int, opts RunOptions) (int64, error) {
	src, err := asSource(e, func() (*os.File, error) { return os.Open(f.Path) })
	if err != nil {
		return offset, &Error{Code: moveproto.SourceBusy, Message: moveproto.SourceBusy.SafeMessage()}
	}
	defer src.Close()
	if _, err := src.Seek(offset, io.SeekStart); err != nil {
		return offset, err
	}
	buf := make([]byte, chunk)
	for offset < f.Size {
		if err := ctx.Err(); err != nil {
			return offset, err
		}
		n := chunk
		if remaining := f.Size - offset; int64(n) > remaining {
			n = int(remaining)
		}
		if _, err := io.ReadFull(src, buf[:n]); err != nil {
			return offset, &Error{Code: moveproto.SourceChanged, Message: moveproto.SourceChanged.SafeMessage()}
		}
		sum := sha256.Sum256(buf[:n])
		start := time.Now()
		durable, err := e.PutChunk(t.BatchID, f.FileID, epoch, offset, buf[:n], hex.EncodeToString(sum[:]))
		if err != nil {
			return offset, err
		}
		if durable != offset+int64(n) {
			return offset, &Error{Code: moveproto.OffsetConflict, Message: moveproto.OffsetConflict.SafeMessage()}
		}
		offset = durable
		if opts.Progress != nil {
			opts.Progress(f.Name, offset, f.Size)
		}
		// 块间限速：等待放在请求之间。
		if mbps > 0 {
			want := time.Duration(float64(n) * 8 / (float64(mbps) * 1e6) * float64(time.Second))
			if elapsed := time.Since(start); elapsed < want {
				if err := sleepCtx(ctx, want-elapsed); err != nil {
					return offset, err
				}
			}
		}
	}
	return offset, nil
}

func nextBackoff(b time.Duration) time.Duration {
	next := b * 2
	if next > 60*time.Second {
		next = 60 * time.Second
	}
	// 简单抖动：±25%。
	var j [1]byte
	rand.Read(j[:])
	delta := time.Duration(int64(next) / 4 * int64(j[0]) / 255)
	return next - time.Duration(int64(next)/8) + delta
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// verifyReceipt 逐项核对回执：集合相等、无重复、挑战与身份一致。
// 只有一个 success 布尔值不够；旧回执脱机不可用于授权删除。
func verifyReceipt(r *moveproto.Receipt, t *Task, challenge string, caps moveproto.Capabilities) error {
	bad := &Error{Code: moveproto.HashMismatch, Message: "回执与冻结清单不一致"}
	if r.Protocol != moveproto.Version || r.Challenge != challenge || r.BatchID != t.BatchID || r.Digest != t.Digest {
		return bad
	}
	if r.VolumeID != caps.VolumeID || r.Epoch != caps.MountEpoch || r.DirID != t.DirID {
		return bad
	}
	if r.Protection != "copy" || r.Expires <= time.Now().UnixMilli() {
		return bad
	}
	if len(r.Files) != len(t.Files) {
		return bad
	}
	byID := map[string]moveproto.ReceiptFile{}
	for _, f := range r.Files {
		if _, dup := byID[f.FileID]; dup {
			return bad
		}
		byID[f.FileID] = f
	}
	for _, f := range t.Files {
		rf, ok := byID[f.FileID]
		if !ok || rf.Name != f.Name || rf.Size != f.Size || rf.SHA256 != f.SHA256 || rf.FinalIdentity == "" {
			return bad
		}
	}
	return nil
}
