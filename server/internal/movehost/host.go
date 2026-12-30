package movehost

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"liteplay/server/internal/moveproto"
	"liteplay/server/internal/movesource"
)

const (
	previewTTL      = 10 * time.Minute
	maxPreviews     = 16
	eventRingCap    = 4096
	maxEventsPerReq = 512
)

// Host 是当前用户模式与服务模式共用的宿主。同一数据目录同一时刻只允许
// 一个宿主实例（独占锁）；任务队列串行执行，两个模式不得同时处理同一清单。
type Host struct {
	PairAddress  string // Public address from the portable package, never a token.
	pair         *pairSession
	Engine       *movesource.Engine
	Mode         string // user 或 service
	OwnerSID     string // 唯一获准调用者（首版一位绑定用户）
	ServiceIdent string // 服务模式运行身份描述
	Build        string

	bindingMu sync.RWMutex
	mu        sync.Mutex
	previews  map[string]*preview
	jobs      map[string]*job
	queue     []*job
	wake      chan struct{}
	events    []Event
	nextSeq   int64
	oldestSeq int64
	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	started   bool
	closed    bool
	lock      *instanceLock
}

type preview struct {
	task       *movesource.Task
	confirm    string
	expires    int64
	consumed   bool
	submitting bool
}

type job struct {
	batchID  string
	kind     string // transfer 或 cleanup
	task     *movesource.Task
	opts     movesource.RunOptions
	imp      func(func() error) error
	impClose func()
	ctx      context.Context
	cancel   context.CancelFunc
	state    string // queued/running/done/failed/cancelled
	errMsg   string
}

// NewHost 创建宿主并持有数据目录独占锁。ownerSID 为空时拒绝启动
// （服务模式的拥有者由安装时登记，当前用户模式由宿主进程取真实 SID）。
func NewHost(e *movesource.Engine, mode, ownerSID, build string) (*Host, error) {
	if e == nil {
		return nil, errors.New("缺少引擎")
	}
	if mode != "user" && mode != "service" {
		return nil, errors.New("运行模式不合法")
	}
	if ownerSID == "" {
		return nil, errors.New("缺少获准调用者身份")
	}
	lock, err := acquireLock(filepath.Join(e.Dir, "instance.lock"))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	h := &Host{
		Engine: e, Mode: mode, OwnerSID: ownerSID, Build: build,
		previews: map[string]*preview{}, jobs: map[string]*job{},
		wake: make(chan struct{}, 1), ctx: ctx, cancel: cancel,
		lock: lock, nextSeq: 0, oldestSeq: 1,
	}
	return h, nil
}

// Close 停止队列：取消在途任务（停在分块或单文件边界），等待退出，释放锁。
func (h *Host) Close() error {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	for _, j := range h.jobs {
		j.cancel()
		if j.state == "queued" && j.impClose != nil {
			j.impClose()
		}
	}
	h.mu.Unlock()
	h.cancel()
	select {
	case h.wake <- struct{}{}:
	default:
	}
	h.wg.Wait()
	return h.lock.release()
}

// Serve 在已鉴权连接上处理控制消息，直到连接关闭。
// 每条消息先复核调用者 SID（管道 ACL 之外的第二道防线，A08）。
func (h *Host) Serve(conn Conn, caller Caller) {
	defer conn.Close()
	for {
		raw, err := conn.ReadFrame()
		if err != nil {
			return
		}
		req, err := decodeRequest(raw)
		if err != nil {
			code := CodeBadRequest
			if errors.Is(err, errVersion) {
				code = CodeVersion
			}
			resp := failResp("", code, "请求被拒绝："+err.Error())
			if b, e := encodeResponse(resp); e == nil {
				conn.WriteFrame(b)
			}
			continue
		}
		var resp *Response
		if caller.SID != h.OwnerSID {
			resp = failResp(req.RequestID, CodeDenied, "调用者身份与绑定用户不符")
		} else {
			resp = h.dispatch(req, caller)
		}
		b, err := encodeResponse(resp)
		if err != nil {
			return
		}
		if err := conn.WriteFrame(b); err != nil {
			return
		}
	}
}

func (h *Host) dispatch(req *Request, caller Caller) *Response {
	// 绑定变更与准备、确认、排队互斥，防止旧清单发往新设备。
	switch req.Op {
	case "import", "forget", "enroll", "pair-confirm":
		h.bindingMu.Lock()
		defer h.bindingMu.Unlock()
		h.mu.Lock()
		for _, j := range h.jobs {
			if j.state == "running" || j.state == "queued" {
				h.mu.Unlock()
				return failResp(req.RequestID, CodeBusy, "请先等待任务结束或停止任务再更换绑定")
			}
		}
		if req.Op != "pair-confirm" {
			h.clearPair()
		}
		clear(h.previews)
		h.mu.Unlock()
	default:
		h.bindingMu.RLock()
		defer h.bindingMu.RUnlock()
	}
	switch req.Op {
	case "pair-start", "pair-status", "pair-cancel":
		return h.pairRequest(req)
	case "pair-confirm":
		return h.confirmPair(req)
	case "hello":
		return h.opHello(req)
	case "import":
		return h.opImport(req)
	case "enroll":
		return h.opEnroll(req)
	case "status":
		return h.opStatus(req)
	case "dirs":
		return h.opDirs(req)
	case "preview":
		return h.opPreview(req, caller)
	case "confirm":
		return h.opConfirm(req, caller)
	case "tasks":
		return h.opTasks(req)
	case "task":
		return h.opTask(req)
	case "pause", "resume", "cancel":
		return h.opControl(req, caller)
	case "cleanup-status":
		return h.opCleanupStatus(req)
	case "cleanup-retry":
		return h.opCleanupRetry(req, caller)
	case "cleanup-cancel":
		return h.opCleanupCancel(req)
	case "cleanup-keep":
		return h.opCleanupKeep(req)
	case "cleanup-confirm":
		return h.opCleanupConfirm(req)
	case "events":
		return h.opEvents(req)
	case "forget":
		return h.opForget(req)
	default:
		return failResp(req.RequestID, CodeBadRequest, "未知操作")
	}
}

func (h *Host) opHello(req *Request) *Response {
	h.mu.Lock()
	running, queued := 0, len(h.queue)
	for _, j := range h.jobs {
		if j.state == "running" {
			running++
		}
	}
	next := h.nextSeq
	h.mu.Unlock()
	info := &HelloInfo{
		HostVersion: ProtocolVersion, Mode: h.Mode, EngineBuild: h.Build,
		RunningJobs: running, QueueLength: queued, NextSeq: next,
		ServiceIdent: h.ServiceIdent,
	}
	if st, err := h.Engine.LoadBinding(); err == nil {
		info.Bound = true
		info.Enrolled = st.Enrolled
		info.Alias = st.Binding.Alias
		info.Fingerprint = st.Binding.Fingerprint
	}
	return &Response{RequestID: req.RequestID, Code: CodeOK, Hello: info}
}

func (h *Host) opImport(req *Request) *Response {
	raw, err := base64.StdEncoding.DecodeString(req.Binding)
	if err != nil {
		return failResp(req.RequestID, CodeBadRequest, "绑定材料编码不合法")
	}
	if len(raw) == 0 || len(raw) > moveproto.MaxBindingBytes {
		return failResp(req.RequestID, CodeBadRequest, "绑定文件超出大小限制")
	}
	st, err := h.Engine.ImportBinding(raw)
	if err != nil {
		return engineFail(req.RequestID, err)
	}
	return &Response{RequestID: req.RequestID, Code: CodeOK, Binding: st}
}

func (h *Host) opEnroll(req *Request) *Response {
	st, err := h.Engine.Enroll(req.Alias)
	if err != nil {
		return engineFail(req.RequestID, err)
	}
	return &Response{RequestID: req.RequestID, Code: CodeOK, Binding: st}
}

func (h *Host) opStatus(req *Request) *Response {
	st, err := h.Engine.LoadBinding()
	if err != nil {
		return engineFail(req.RequestID, err)
	}
	resp := &Response{RequestID: req.RequestID, Code: CodeOK, Binding: st}
	if st.Enrolled && !st.NeedsReview {
		caps, err := h.Engine.Capabilities()
		if err != nil {
			resp.Code = CodeEngine
			resp.Message = err.Error()
			var pe *movesource.Error
			if errors.As(err, &pe) {
				resp.EngineCode = string(pe.Code)
				resp.Message = pe.Message
			}
			return resp
		}
		resp.Capabilities = &caps
	}
	return resp
}

func (h *Host) opDirs(req *Request) *Response {
	page, err := h.Engine.Dirs(req.DirID, req.Cursor)
	if err != nil {
		return engineFail(req.RequestID, err)
	}
	return &Response{RequestID: req.RequestID, Code: CodeOK, Page: &page}
}

// opPreview 冻结清单但不提交。选择器返回的路径由引擎重新核验
// （常规文件、视频类型、非零字节、批内重名）；服务模式下以调用者
// 身份打开文件，严禁借服务账号越权（A09）。
func (h *Host) opPreview(req *Request, caller Caller) *Response {
	mode := req.Mode
	if mode == "" {
		mode = "copy"
	}
	if mode != "copy" && mode != "move" {
		return failResp(req.RequestID, CodeBadRequest, "模式不合法")
	}
	if len(req.Paths) == 0 || len(req.Paths) > moveproto.MaxBatchFiles {
		return failResp(req.RequestID, CodeBadRequest, "文件数量需在 1 至 100 之间")
	}
	if req.DirID == "" {
		return failResp(req.RequestID, CodeBadRequest, "请先选择目标目录")
	}
	if caller.Impersonate == nil && h.Mode == "service" {
		return failResp(req.RequestID, CodeDenied, "无法取得调用者身份")
	}
	engine := h.Engine.ForSource(caller.Impersonate)
	var task *movesource.Task
	var err error
	if mode == "move" {
		task, err = engine.PrepareMove(req.Paths, req.DirID)
	} else {
		task, err = engine.Prepare(req.Paths, req.DirID)
	}
	if err != nil {
		return engineFail(req.RequestID, err)
	}
	caps, err := h.Engine.Capabilities()
	if err != nil {
		return engineFail(req.RequestID, err)
	}
	confirm := randomToken()
	p := &preview{task: task, confirm: confirm, expires: h.nowMillis() + int64(previewTTL/time.Millisecond)}
	id := randomToken()
	h.mu.Lock()
	h.gcPreviewsLocked()
	if len(h.previews) >= maxPreviews {
		h.mu.Unlock()
		return failResp(req.RequestID, CodeBusy, "短时间内检查次数过多，请稍后再试")
	}
	h.previews[id] = p
	h.mu.Unlock()
	info := &PreviewInfo{
		PreviewID: id, Digest: task.Digest, Mode: task.Mode, DirID: task.DirID,
		Confirm: confirm, TotalBytes: 0, Expires: p.expires, CanMove: caps.CanMove,
	}
	if !caps.Writable {
		info.Warnings = append(info.Warnings, "目标当前只读，无法传输")
	}
	for _, f := range task.Files {
		info.Files = append(info.Files, PreviewFile{Name: f.Name, Size: f.Size})
		info.TotalBytes += f.Size
	}
	if info.TotalBytes > caps.FreeBytes {
		info.Warnings = append(info.Warnings, "目标剩余空间不足，请腾出空间后重新检查文件")
	}
	return &Response{RequestID: req.RequestID, Code: CodeOK, Preview: info}
}

func (h *Host) nowMillis() int64 {
	if h.Engine.Now != nil {
		return h.Engine.Now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

// opConfirm 重验后持久化授权并启动任务。一次性确认标识防双击与重放：
// 同标识同内容幂等返回同一批次；条目、目标或模式变化必须重新预览确认（D04）。
func (h *Host) opConfirm(req *Request, caller Caller) *Response {
	if req.PreviewID == "" || req.Confirm == "" {
		return failResp(req.RequestID, CodeBadRequest, "缺少确认信息，请重新检查文件")
	}
	h.mu.Lock()
	p, ok := h.previews[req.PreviewID]
	if !ok {
		h.mu.Unlock()
		return failResp(req.RequestID, CodeNotFound, "检查结果已失效，请重新检查文件")
	}
	if h.nowMillis() > p.expires {
		delete(h.previews, req.PreviewID)
		h.mu.Unlock()
		return failResp(req.RequestID, CodeNotFound, "检查结果已过期，请重新检查文件")
	}
	if req.Confirm != p.confirm || req.Digest != p.task.Digest || req.Mode != p.task.Mode {
		h.mu.Unlock()
		return failResp(req.RequestID, CodeConflict, "文件、目录或传输方式已变化，请重新检查文件")
	}
	if j, ok := h.jobs[p.task.BatchID]; ok {
		info := h.taskInfoLocked(p.task, j)
		h.mu.Unlock()
		return &Response{RequestID: req.RequestID, Code: CodeOK, Task: &info}
	}
	if p.submitting {
		h.mu.Unlock()
		return failResp(req.RequestID, CodeBusy, "确认正在处理，请勿重复提交")
	}
	p.submitting = true
	p.consumed = true
	task := p.task
	h.mu.Unlock()

	submitErr := h.Engine.SaveTask(task)
	if submitErr == nil {
		submitErr = h.Engine.Submit(task)
	}
	h.mu.Lock()
	p.submitting = false
	if submitErr != nil {
		h.mu.Unlock()
		// 提交失败不撤销确认：同标识重试沿用同一批次（引擎重放安全）。
		return engineFail(req.RequestID, submitErr)
	}
	if h.closed {
		h.mu.Unlock()
		return failResp(req.RequestID, CodeBusy, "宿主正在停止")
	}
	j := h.newJobLocked(task, "transfer", caller, req.MaxMbps, req.ChunkBytes)
	if j == nil {
		h.mu.Unlock()
		return failResp(req.RequestID, CodeDenied, "无法取得调用者身份，任务未启动")
	}
	h.jobs[task.BatchID] = j
	h.queue = append(h.queue, j)
	h.startWorkerLocked()
	info := h.taskInfoLocked(task, j)
	h.mu.Unlock()
	select {
	case h.wake <- struct{}{}:
	default:
	}
	h.emit(Event{BatchID: task.BatchID, Kind: "state", State: "queued"})
	return &Response{RequestID: req.RequestID, Code: CodeOK, Task: &info}
}

func (h *Host) newJobLocked(task *movesource.Task, kind string, caller Caller, mbps, chunk int) *job {
	ctx, cancel := context.WithCancel(h.ctx)
	j := &job{
		batchID: task.BatchID, kind: kind, task: task,
		opts: movesource.RunOptions{MaxMbps: mbps, ChunkBytes: chunk},
		ctx:  ctx, cancel: cancel, state: "queued",
	}
	// 服务模式：后台任务持有独立寿命的调用者令牌副本，连接断开不失效。
	if caller.JobImpersonate != nil {
		imp, closer, err := caller.JobImpersonate()
		if err != nil || imp == nil || closer == nil {
			if closer != nil {
				closer()
			}
			cancel()
			return nil
		}
		j.imp, j.impClose = imp, closer
	} else if h.Mode == "service" {
		cancel()
		return nil
	}
	return j
}

func (h *Host) startWorkerLocked() {
	if h.started {
		return
	}
	h.started = true
	h.wg.Add(1)
	go h.worker()
}

// worker 串行执行队列：首版单在途任务，与接收端单写任务一致。
func (h *Host) worker() {
	defer h.wg.Done()
	for {
		h.mu.Lock()
		if h.closed {
			h.mu.Unlock()
			return
		}
		var j *job
		if len(h.queue) > 0 {
			j = h.queue[0]
			h.queue = h.queue[1:]
			j.state = "running"
		}
		h.mu.Unlock()
		if j == nil {
			select {
			case <-h.wake:
				continue
			case <-h.ctx.Done():
				return
			}
		}
		h.emit(Event{BatchID: j.batchID, Kind: "state", State: "running"})
		err := h.runJob(j)
		if j.impClose != nil {
			j.impClose()
		}
		h.mu.Lock()
		switch {
		case j.ctx.Err() != nil && errors.Is(j.ctx.Err(), context.Canceled):
			j.state = "cancelled"
		case err != nil:
			j.state = "failed"
			j.errMsg = safeJobError(err)
		default:
			j.state = "done"
		}
		state, msg := j.state, j.errMsg
		h.mu.Unlock()
		ev := Event{BatchID: j.batchID, Kind: "state", State: state, Message: msg}
		h.emit(ev)
	}
}

// safeJobError 只保留错误分类与安全说明，不含路径与凭据。
func safeJobError(err error) string {
	var pe *movesource.Error
	if errors.As(err, &pe) {
		return pe.Message
	}
	return "任务中断，请检查连接、权限与清理记录"
}

func (h *Host) runJob(j *job) error {
	opts := j.opts
	opts.Progress = func(name string, done, total int64) {
		h.emit(Event{BatchID: j.batchID, Kind: "progress", File: name, Done: done, Total: total})
	}
	engine := h.Engine.ForSource(j.imp)

	if j.kind == "cleanup" {
		rep, err := engine.RetryCleanup(j.ctx, j.task, opts)
		if rep != nil {
			h.emit(Event{BatchID: j.batchID, Kind: "cleanup", State: rep.State,
				Deleted: rep.Deleted, Retained: rep.Retained, Unknown: rep.Unknown})
		}
		return err
	}
	rec, err := engine.Run(j.ctx, j.task, opts)
	if err != nil {
		return err
	}
	h.emit(Event{BatchID: j.batchID, Kind: "state", State: "committed",
		Message: fmt.Sprintf("%d 个文件已发布并回读核验", len(rec.Files))})
	if j.task.Mode == "move" {
		rep, err := engine.RunCleanup(j.ctx, j.task, opts)
		if rep != nil {
			h.emit(Event{BatchID: j.batchID, Kind: "cleanup", State: rep.State,
				Deleted: rep.Deleted, Retained: rep.Retained, Unknown: rep.Unknown})
		}
		if err != nil {
			return err
		}
		if rep.State != "done" {
			return fmt.Errorf("清理未完成：已清理 %d 保留 %d 未知 %d", rep.Deleted, rep.Retained, rep.Unknown)
		}
	}
	return nil
}

func (h *Host) opTasks(req *Request) *Response {
	entries, err := filepath.Glob(filepath.Join(h.Engine.Dir, "task-*.json"))
	if err != nil {
		return failResp(req.RequestID, CodeEngine, "无法读取任务目录")
	}
	var tasks []TaskInfo
	for _, path := range entries {
		batchID := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "task-"), ".json")
		task, err := h.Engine.LoadTask(batchID)
		if err != nil {
			continue
		}
		h.mu.Lock()
		info := h.taskInfoLocked(task, h.jobs[batchID])
		h.mu.Unlock()
		tasks = append(tasks, info)
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].Created > tasks[j].Created })
	h.mu.Lock()
	next := h.nextSeq
	h.mu.Unlock()
	return &Response{RequestID: req.RequestID, Code: CodeOK, Tasks: tasks, NextSeq: next}
}

func (h *Host) taskInfoLocked(task *movesource.Task, j *job) TaskInfo {
	info := TaskInfo{BatchID: task.BatchID, Mode: task.Mode, Created: task.Created,
		FileCount: len(task.Files), State: "idle"}
	for _, f := range task.Files {
		info.TotalBytes += f.Size
	}
	if j != nil {
		info.State = j.state
		info.Error = j.errMsg
	}
	if task.Cancelled {
		info.State, info.Error = "cancelled", ""
	}
	return info
}

// 失败后再取消时，旧 worker 已退出，不能依赖它刷新界面。只有接收端
// 确认取消后，才把终态保存到本地任务，便于重启后继续显示。
func (h *Host) recordCancelled(req *Request) *Response {
	task, err := h.Engine.LoadTask(req.BatchID)
	if err != nil {
		return engineFail(req.RequestID, err)
	}
	if !task.Cancelled {
		task.Cancelled = true
		if err := h.Engine.SaveTask(task); err != nil {
			return engineFail(req.RequestID, err)
		}
	}
	h.mu.Lock()
	if j := h.jobs[req.BatchID]; j != nil {
		j.cancel()
		j.state, j.errMsg = "cancelled", ""
	}
	info := h.taskInfoLocked(task, nil)
	h.mu.Unlock()
	h.emit(Event{BatchID: req.BatchID, Kind: "state", State: "cancelled"})
	return &Response{RequestID: req.RequestID, Code: CodeOK, Task: &info}
}

func (h *Host) opTask(req *Request) *Response {
	if req.BatchID == "" {
		return failResp(req.RequestID, CodeBadRequest, "缺少批次编号")
	}
	st, err := h.Engine.BatchStatus(req.BatchID)
	if err != nil {
		return engineFail(req.RequestID, err)
	}
	return &Response{RequestID: req.RequestID, Code: CodeOK, Status: &st}
}

func (h *Host) opControl(req *Request, caller Caller) *Response {
	if req.BatchID == "" {
		return failResp(req.RequestID, CodeBadRequest, "缺少批次编号")
	}
	switch req.Op {
	case "pause":
		if err := h.Engine.Pause(req.BatchID, req.Revision); err != nil {
			return engineFail(req.RequestID, err)
		}
	case "cancel":
		h.stopLocalJob(req.BatchID)
		if task, err := h.Engine.LoadTask(req.BatchID); err == nil && task.Mode == "move" {
			if err = h.Engine.CancelCleanup(req.BatchID); err != nil {
				return engineFail(req.RequestID, err)
			}
		}
		if err := h.Engine.Cancel(req.BatchID, req.Revision); err != nil {
			// 上一次取消可能已生效但响应丢失，不要把重复取消显示为接收端忙。
			st, statusErr := h.Engine.BatchStatus(req.BatchID)
			if statusErr != nil || st.State != moveproto.StateCancelled {
				return engineFail(req.RequestID, err)
			}
		}
		return h.recordCancelled(req)
	case "resume":
		// 继续/重试：远端若暂停先恢复，再重新入队从权威进度续传。
		st, err := h.Engine.BatchStatus(req.BatchID)
		if err != nil {
			return engineFail(req.RequestID, err)
		}
		if st.State == moveproto.StateCancelled {
			return h.recordCancelled(req)
		}
		if st.State == moveproto.StatePaused {
			rev := req.Revision
			if rev == 0 {
				rev = st.Revision
			}
			if err := h.Engine.Resume(req.BatchID, rev); err != nil {
				return engineFail(req.RequestID, err)
			}
		}
		task, err := h.Engine.LoadTask(req.BatchID)
		if err != nil {
			return engineFail(req.RequestID, err)
		}
		h.mu.Lock()
		if h.closed {
			h.mu.Unlock()
			return failResp(req.RequestID, CodeBusy, "宿主正在停止")
		}
		if j, ok := h.jobs[req.BatchID]; ok && (j.state == "queued" || j.state == "running") {
			info := h.taskInfoLocked(task, j)
			h.mu.Unlock()
			return &Response{RequestID: req.RequestID, Code: CodeOK, Task: &info}
		}
		j := h.newJobLocked(task, "transfer", caller, req.MaxMbps, req.ChunkBytes)
		if j == nil {
			h.mu.Unlock()
			return failResp(req.RequestID, CodeDenied, "无法取得调用者身份，任务未启动")
		}
		h.jobs[req.BatchID] = j
		h.queue = append(h.queue, j)
		h.startWorkerLocked()
		info := h.taskInfoLocked(task, j)
		h.mu.Unlock()
		select {
		case h.wake <- struct{}{}:
		default:
		}
		return &Response{RequestID: req.RequestID, Code: CodeOK, Task: &info}
	}
	return &Response{RequestID: req.RequestID, Code: CodeOK}
}

func (h *Host) opCleanupStatus(req *Request) *Response {
	if req.BatchID == "" {
		return failResp(req.RequestID, CodeBadRequest, "缺少批次编号")
	}
	rep, err := h.Engine.CleanupStatus(req.BatchID)
	if err != nil {
		return engineFail(req.RequestID, err)
	}
	return &Response{RequestID: req.RequestID, Code: CodeOK, Cleanup: rep}
}

func (h *Host) opCleanupRetry(req *Request, caller Caller) *Response {
	if req.BatchID == "" {
		return failResp(req.RequestID, CodeBadRequest, "缺少批次编号")
	}
	task, err := h.Engine.LoadTask(req.BatchID)
	if err != nil {
		return engineFail(req.RequestID, err)
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return failResp(req.RequestID, CodeBusy, "宿主正在停止")
	}
	if j, ok := h.jobs[req.BatchID]; ok && (j.state == "queued" || j.state == "running") {
		info := h.taskInfoLocked(task, j)
		h.mu.Unlock()
		return &Response{RequestID: req.RequestID, Code: CodeOK, Task: &info}
	}
	j := h.newJobLocked(task, "cleanup", caller, req.MaxMbps, req.ChunkBytes)
	if j == nil {
		h.mu.Unlock()
		return failResp(req.RequestID, CodeDenied, "无法取得调用者身份，任务未启动")
	}
	h.jobs[req.BatchID] = j
	h.queue = append(h.queue, j)
	h.startWorkerLocked()
	info := h.taskInfoLocked(task, j)
	h.mu.Unlock()
	select {
	case h.wake <- struct{}{}:
	default:
	}
	return &Response{RequestID: req.RequestID, Code: CodeOK, Task: &info}
}

func (h *Host) stopLocalJob(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if j := h.jobs[id]; j != nil {
		j.cancel()
	}
}
func (h *Host) opCleanupCancel(req *Request) *Response {
	if req.BatchID == "" {
		return failResp(req.RequestID, CodeBadRequest, "缺少批次编号")
	}
	h.stopLocalJob(req.BatchID)
	if err := h.Engine.CancelCleanup(req.BatchID); err != nil {
		return engineFail(req.RequestID, err)
	}
	return &Response{RequestID: req.RequestID, Code: CodeOK}
}

func (h *Host) opCleanupKeep(req *Request) *Response {
	if req.BatchID == "" {
		return failResp(req.RequestID, CodeBadRequest, "缺少批次编号")
	}
	h.stopLocalJob(req.BatchID)
	rep, err := h.Engine.KeepCleanup(req.BatchID)
	if err != nil {
		return engineFail(req.RequestID, err)
	}
	return &Response{RequestID: req.RequestID, Code: CodeOK, Cleanup: rep}
}

func (h *Host) opCleanupConfirm(req *Request) *Response {
	if req.BatchID == "" || req.FileID == "" {
		return failResp(req.RequestID, CodeBadRequest, "缺少批次编号或文件引用")
	}
	rep, err := h.Engine.ConfirmCleanup(req.BatchID, req.FileID, req.Result)
	if err != nil {
		return engineFail(req.RequestID, err)
	}
	return &Response{RequestID: req.RequestID, Code: CodeOK, Cleanup: rep}
}

// opEvents 返回 since 之后的事件（进度可合并）。断线后界面先读 tasks
// 快照再续事件；删除结果的权威记录在清理账本，事件环溢出不丢结果。
func (h *Host) opEvents(req *Request) *Response {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []Event
	if req.Since < h.oldestSeq-1 {
		out = append(out, Event{Seq: h.oldestSeq - 1, Kind: "gap",
			Message: "事件过旧，请刷新任务快照；清理结果以 cleanup-status 为准"})
	}
	for _, ev := range h.events {
		if ev.Seq > req.Since {
			out = append(out, ev)
			if len(out) >= maxEventsPerReq {
				break
			}
		}
	}
	return &Response{RequestID: req.RequestID, Code: CodeOK, Events: out, NextSeq: h.nextSeq}
}

func (h *Host) opForget(req *Request) *Response {
	h.mu.Lock()
	for _, j := range h.jobs {
		if j.state == "queued" || j.state == "running" {
			h.mu.Unlock()
			return failResp(req.RequestID, CodeBusy, "仍有任务在队列中，请先取消或等待完成")
		}
	}
	h.mu.Unlock()
	if err := h.Engine.Forget(); err != nil {
		return engineFail(req.RequestID, err)
	}
	return &Response{RequestID: req.RequestID, Code: CodeOK}
}

func (h *Host) emit(ev Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.nextSeq++
	ev.Seq = h.nextSeq
	ev.Time = time.Now().UnixMilli()
	h.events = append(h.events, ev)
	if len(h.events) > eventRingCap {
		drop := len(h.events) - eventRingCap
		h.oldestSeq = h.events[drop-1].Seq + 1
		h.events = h.events[drop:]
	}
}

func (h *Host) gcPreviewsLocked() {
	now := h.nowMillis()
	for id, p := range h.previews {
		if now > p.expires {
			delete(h.previews, id)
		}
	}
}

func randomToken() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// WriteHostInfo 把管道发现信息写入数据目录（公开信息，不含秘密）。
// 管理器据此定位管道；服务模式数据目录在受控 ProgramData 子目录。
func WriteHostInfo(dir, pipe, mode, build string, pid int) error {
	info := fmt.Sprintf("{\"pipe\":%q,\"mode\":%q,\"hostVersion\":%q,\"build\":%q,\"pid\":%d,\"started\":%d}\n",
		pipe, mode, ProtocolVersion, build, pid, time.Now().UnixMilli())
	tmp, err := os.CreateTemp(dir, ".host-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(info); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if mode == "service" {
		rec, err := LoadOwner(dir)
		if err != nil {
			return err
		}
		if err = grantDiscovery(tmp.Name(), rec.OwnerSID); err != nil {
			return err
		}
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, "host.json"))
}
