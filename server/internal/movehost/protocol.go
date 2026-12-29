// Package movehost 实现 Windows 发送端宿主：当前用户模式与 SCM 服务模式
// 共用同一引擎与任务队列，通过受 ACL 保护的命名管道向本机管理器提供
// 小型控制消息（契约 2.3）。调用者身份来自系统安全上下文（真实 SID），
// 不采用请求自报账号；桌面层没有独立的“删除某路径”API，清理只能走
// 引擎的整批删除闸门。协议层与宿主核心可跨平台测试；命名管道、SCM 与
// 单实例锁的 Windows 实现由构建标签隔离。
package movehost

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"liteplay/server/internal/moveproto"
	"liteplay/server/internal/movesource"
)

// ProtocolVersion 是本机管道协议版本。界面与宿主不一致时禁止提交。
const ProtocolVersion = "1"

// MaxFrameBytes 是单条控制消息上限（绑定文件、清单与路径列表都在其内）。
const MaxFrameBytes = 1 << 20

// 宿主层应答码。引擎错误另带 EngineCode（moveproto 码）供界面分类。
const (
	CodeOK         = "OK"
	CodeDenied     = "DENIED"
	CodeBadRequest = "BAD_REQUEST"
	CodeConflict   = "CONFLICT"
	CodeBusy       = "BUSY"
	CodeNotFound   = "NOT_FOUND"
	CodeVersion    = "VERSION_MISMATCH"
	CodeEngine     = "ENGINE_ERROR"
)

// Request 是管理器发来的控制消息。业务数据不放 URL；未知字段拒绝。
type Request struct {
	Protocol   string   `json:"protocol"`
	RequestID  string   `json:"requestId"`
	Op         string   `json:"op"`
	Binding    string   `json:"binding,omitempty"` // base64 原始 .lpmove（import）
	Alias      string   `json:"alias,omitempty"`
	DirID      string   `json:"dirId,omitempty"`
	Cursor     string   `json:"cursor,omitempty"`
	Paths      []string `json:"paths,omitempty"` // 选择器结果，宿主重新核验
	PreviewID  string   `json:"previewId,omitempty"`
	Digest     string   `json:"digest,omitempty"`
	Mode       string   `json:"mode,omitempty"`
	Confirm    string   `json:"confirm,omitempty"` // 一次性确认标识
	BatchID    string   `json:"batchId,omitempty"`
	Revision   int64    `json:"revision,omitempty"`
	FileID     string   `json:"fileId,omitempty"`
	Result     string   `json:"result,omitempty"`
	Since      int64    `json:"since,omitempty"`
	MaxMbps    int      `json:"maxMbps,omitempty"`
	ChunkBytes int      `json:"chunkBytes,omitempty"`
}

// HelloInfo 是连接握手返回的宿主身份与能力摘要（不含秘密）。
type HelloInfo struct {
	HostVersion  string `json:"hostVersion"`
	Mode         string `json:"mode"` // user 或 service
	EngineBuild  string `json:"engineBuild"`
	Bound        bool   `json:"bound"`
	Enrolled     bool   `json:"enrolled"`
	Alias        string `json:"alias,omitempty"`
	Fingerprint  string `json:"fingerprint,omitempty"`
	RunningJobs  int    `json:"runningJobs"`
	QueueLength  int    `json:"queueLength"`
	NextSeq      int64  `json:"nextSeq"`
	ServiceIdent string `json:"serviceIdent,omitempty"` // 服务运行身份（仅服务模式）
}

// PreviewInfo 是冻结预览。确认前不发送任何媒体。
type PreviewInfo struct {
	PreviewID  string        `json:"previewId"`
	Digest     string        `json:"digest"`
	Mode       string        `json:"mode"`
	DirID      string        `json:"dirId"`
	Confirm    string        `json:"confirm"` // 一次性确认标识，仅经鉴权管道返回
	Files      []PreviewFile `json:"files"`
	TotalBytes int64         `json:"totalBytes"`
	Expires    int64         `json:"expires"`
	CanMove    bool          `json:"canMove"`
	Warnings   []string      `json:"warnings,omitempty"`
}

// PreviewFile 只含显示名与大小；绝对路径不出宿主。
type PreviewFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// TaskInfo 是本机任务摘要。State 为宿主队列状态；远端权威状态另查 task。
type TaskInfo struct {
	BatchID    string `json:"batchId"`
	Mode       string `json:"mode"`
	Created    int64  `json:"created"`
	FileCount  int    `json:"fileCount"`
	TotalBytes int64  `json:"totalBytes"`
	State      string `json:"state"` // idle/queued/running/done/failed/cancelled
	Error      string `json:"error,omitempty"`
}

// Event 是进度与结果事件。只经鉴权管道发给本机界面，不落盘、不进日志。
// 删除结果的权威记录在清理账本（cleanup-status），事件环溢出不丢结果。
type Event struct {
	Seq      int64  `json:"seq"`
	Time     int64  `json:"time"`
	BatchID  string `json:"batchId,omitempty"`
	Kind     string `json:"kind"` // progress/state/cleanup/gap
	File     string `json:"file,omitempty"`
	Done     int64  `json:"done,omitempty"`
	Total    int64  `json:"total,omitempty"`
	State    string `json:"state,omitempty"`
	Message  string `json:"message,omitempty"`
	Deleted  int    `json:"deleted,omitempty"`
	Retained int    `json:"retained,omitempty"`
	Unknown  int    `json:"unknown,omitempty"`
}

// Response 是宿主打回管理器的应答。
type Response struct {
	Pair         *PairInfo                 `json:"pair,omitempty"`
	Protocol     string                    `json:"protocol"`
	RequestID    string                    `json:"requestId"`
	Code         string                    `json:"code"`
	Message      string                    `json:"message,omitempty"`
	EngineCode   string                    `json:"engineCode,omitempty"`
	Hello        *HelloInfo                `json:"hello,omitempty"`
	Binding      *movesource.BindingState  `json:"binding,omitempty"`
	Capabilities *moveproto.Capabilities   `json:"capabilities,omitempty"`
	Page         *moveproto.DirPage        `json:"page,omitempty"`
	Preview      *PreviewInfo              `json:"preview,omitempty"`
	Task         *TaskInfo                 `json:"task,omitempty"`
	Tasks        []TaskInfo                `json:"tasks,omitempty"`
	Status       *moveproto.BatchStatus    `json:"status,omitempty"`
	Cleanup      *movesource.CleanupReport `json:"cleanup,omitempty"`
	Events       []Event                   `json:"events,omitempty"`
	NextSeq      int64                     `json:"nextSeq,omitempty"`
}

// Caller 是通过管道鉴权的调用者。SID 来自系统安全上下文；
// Impersonate 在服务模式下以调用者身份执行当前连接内的文件操作（A09）；
// JobImpersonate 为后台任务复制独立寿命的令牌，连接断开后仍有效。
// 当前用户模式两者均为 nil（进程本身即该用户）。
type Caller struct {
	SID            string
	Impersonate    func(fn func() error) error
	JobImpersonate func() (func(func() error) error, func(), error)
}

// Conn 是一条已鉴权的本机连接。实现负责消息边界。
type Conn interface {
	ReadFrame() ([]byte, error)
	WriteFrame([]byte) error
	Close() error
}

// streamConn 在字节流上按 4 字节大端长度分帧（测试与回环用）。
type streamConn struct {
	r io.Reader
	w io.Writer
	c io.Closer
}

func (s *streamConn) ReadFrame() ([]byte, error) {
	var head [4]byte
	if _, err := io.ReadFull(s.r, head[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(head[:])
	if n == 0 || n > MaxFrameBytes {
		return nil, errors.New("消息长度不合法")
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(s.r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func (s *streamConn) WriteFrame(b []byte) error {
	if len(b) == 0 || len(b) > MaxFrameBytes {
		return errors.New("消息长度不合法")
	}
	var head [4]byte
	binary.BigEndian.PutUint32(head[:], uint32(len(b)))
	if _, err := s.w.Write(head[:]); err != nil {
		return err
	}
	_, err := s.w.Write(b)
	return err
}

func (s *streamConn) Close() error {
	if s.c != nil {
		return s.c.Close()
	}
	return nil
}

// NewStreamConn 包装字节流（net.Pipe 等）为分帧连接，仅供测试与本机回环。
func NewStreamConn(r io.Reader, w io.Writer, c io.Closer) Conn {
	return &streamConn{r: r, w: w, c: c}
}

func decodeRequest(raw []byte) (*Request, error) {
	var req Request
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return nil, errors.New("请求格式不合法")
	}
	if req.Protocol != ProtocolVersion {
		return nil, errVersion
	}
	if req.RequestID == "" || len(req.RequestID) > 64 || req.Op == "" {
		return nil, errors.New("缺少请求标识或操作")
	}
	return &req, nil
}

var errVersion = errors.New("协议版本不兼容")

func encodeResponse(resp *Response) ([]byte, error) {
	resp.Protocol = ProtocolVersion
	b, err := json.Marshal(resp)
	if err != nil {
		return nil, err
	}
	if len(b) > MaxFrameBytes {
		return nil, fmt.Errorf("应答超出大小限制")
	}
	return b, nil
}

func failResp(requestID, code, msg string) *Response {
	return &Response{RequestID: requestID, Code: code, Message: msg}
}

// engineFail 把引擎错误映射为宿主应答，保留 moveproto 码供界面分类。
func engineFail(requestID string, err error) *Response {
	var pe *movesource.Error
	if errors.As(err, &pe) {
		return &Response{RequestID: requestID, Code: CodeEngine, EngineCode: string(pe.Code), Message: pe.Message}
	}
	return failResp(requestID, CodeEngine, err.Error())
}
