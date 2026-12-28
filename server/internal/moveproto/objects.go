package moveproto

// 以下数据对象在发送端与接收端共享。接收端负责签发与复核，
// 发送端只按原样消费，不得据此推断授权。

// Limits 公布实际资源限制。
type Limits struct {
	MaxBatchFiles int `json:"maxBatchFiles"`
	MaxDirPage    int `json:"maxDirPage"`
	MaxNameBytes  int `json:"maxNameBytes"`
	ChunkBytes    int `json:"chunkBytes"`
	MinChunkBytes int `json:"minChunkBytes"`
}

// Capabilities 是能力响应。CanMove 表示目标可写且暂存归属已验证；
// 实际删除仍受引擎侧整批删除闸门约束（契约 5.2/5.3）。
type Capabilities struct {
	VolumeAlias string   `json:"volumeAlias"`
	VolumeID    string   `json:"volumeId"`
	MountEpoch  string   `json:"mountEpoch"`
	ScopeID     string   `json:"scopeId"`
	RootDirID   string   `json:"rootDirId"`
	FreeBytes   int64    `json:"freeBytes"`
	Writable    bool     `json:"writable"`
	CanCopy     bool     `json:"canCopy"`
	CanMove     bool     `json:"canMove"`
	MaxMbps     int      `json:"maxMbps"`
	Limits      Limits   `json:"limits"`
	Formats     []string `json:"formats"`
}

// Crumb 是面包屑中的一级。
type Crumb struct {
	DirID string `json:"dirId"`
	Name  string `json:"name"`
}

// DirEntry 是一个可选子目录。空目录同样返回。
type DirEntry struct {
	DirID string `json:"dirId"`
	Name  string `json:"name"`
}

// DirPage 是目录枚举结果。游标绑定目录版本，刷新后旧游标失效。
type DirPage struct {
	DirID      string     `json:"dirId"`
	ParentID   string     `json:"parentId,omitempty"`
	Breadcrumb []Crumb    `json:"breadcrumb"`
	Entries    []DirEntry `json:"entries"`
	NextCursor string     `json:"nextCursor,omitempty"`
	Epoch      string     `json:"epoch"`
	VolumeID   string     `json:"volumeId"`
}

// Device 是已登记的搬移设备摘要（不含凭据）。
type Device struct {
	ID         string `json:"id"`
	Alias      string `json:"alias"`
	Generation int64  `json:"generation"`
	Scope      string `json:"scope"`
	EnrolledAt int64  `json:"enrolledAt"`
	RevokedAt  int64  `json:"revokedAt,omitempty"`
	LastSeen   int64  `json:"lastSeen"`
}

// 分块 PUT 的元数据头。正文为原始二进制，禁止压缩与多段封装。
const (
	HeaderBatch  = "X-Move-Batch"
	HeaderFile   = "X-Move-File"
	HeaderEpoch  = "X-Move-Epoch"
	HeaderOffset = "X-Move-Offset"
	HeaderLength = "X-Move-Length"
	HeaderSHA256 = "X-Move-Sha256"
)

// 批次状态。终态不可被旧请求覆盖。
const (
	StateQueued       = "queued"
	StateTransferring = "transferring"
	StatePaused       = "paused"
	StateVerifying    = "verifying"
	StatePublishing   = "publishing"
	StateCommitted    = "committed"
	StateCancelled    = "cancelled"
	StateFailed       = "failed"
	StateReview       = "review"
)

// 单文件状态。
const (
	FilePending   = "pending"
	FileReceiving = "receiving"
	FileSealed    = "sealed"
	FileVerified  = "verified"
	FilePublished = "published"
	FileConflict  = "conflict"
	FileFailed    = "failed"
	FileReview    = "review"
)

// Preflight 是预检结果。无写入副作用；版本与有效期约束后续提交。
type Preflight struct {
	PreflightID    string   `json:"preflightId"`
	Expires        int64    `json:"expires"`
	EstimateBytes  int64    `json:"estimateBytes"`
	Conflicts      []string `json:"conflicts"`
	FreeBytes      int64    `json:"freeBytes"`
	QuotaRemaining int64    `json:"quotaRemaining"`
}

// FileStatus 是批次内单文件的权威进度。
type FileStatus struct {
	FileID        string `json:"fileId"`
	Name          string `json:"name"`
	Size          int64  `json:"size"`
	SHA256        string `json:"sha256"`
	Order         int    `json:"order"`
	DurableOffset int64  `json:"durableOffset"`
	State         string `json:"state"`
	Error         string `json:"error,omitempty"`
	FinalIdentity string `json:"finalIdentity,omitempty"`
}

// BatchStatus 是批次权威状态。只返回本人批次。
type BatchStatus struct {
	BatchID        string       `json:"batchId"`
	State          string       `json:"state"`
	Revision       int64        `json:"revision"`
	Mode           string       `json:"mode"`
	Files          []FileStatus `json:"files"`
	VerifyProgress int64        `json:"verifyProgress"`
	VerifyTotal    int64        `json:"verifyTotal"`
	Published      int          `json:"published"`
	Conflicts      int          `json:"conflicts"`
	Error          string       `json:"error,omitempty"`
	CommitVersion  int64        `json:"commitVersion,omitempty"`
}

// ReceiptFile 是回执中的单文件最终记录。
type ReceiptFile struct {
	FileID        string `json:"fileId"`
	Name          string `json:"name"`
	Size          int64  `json:"size"`
	SHA256        string `json:"sha256"`
	FinalIdentity string `json:"finalIdentity"`
}

// Receipt 是整批提交凭据。绑定一次性挑战，逐项可核对；
// 旧回执脱机不可用于授权删除。
type Receipt struct {
	Protocol      int           `json:"protocol"`
	ReceiptID     string        `json:"receiptId"`
	Challenge     string        `json:"challenge"`
	Instance      string        `json:"instance"`
	Generation    int64         `json:"generation"`
	BatchID       string        `json:"batchId"`
	Digest        string        `json:"digest"`
	VolumeID      string        `json:"volumeId"`
	Epoch         string        `json:"mountEpoch"`
	DirID         string        `json:"dirId"`
	Files         []ReceiptFile `json:"files"`
	CommitVersion int64         `json:"commitVersion"`
	Protection    string        `json:"protection"`
	Expires       int64         `json:"expires"`
}

// 清理许可与结果。许可只绑定单文件、本次挑战与当前身份，
// 不含任何 Windows 路径；结果仅作对账，源清理事实以 Windows 账本为准。
const (
	CleanupVerifying = "verifying"
	CleanupReady     = "ready"

	CleanupDeleted = "deleted"
	CleanupFailed  = "failed"
	CleanupUnknown = "unknown"
	CleanupKept    = "kept"
)

// CleanupPermit 是单文件在线清理许可。
type CleanupPermit struct {
	ActionID       string `json:"actionId"`
	FileID         string `json:"fileId"`
	Challenge      string `json:"challenge"`
	TargetIdentity string `json:"targetIdentity"`
	Expires        int64  `json:"expires"`
}

// CleanupCheckResult 是 cleanup-check 的权威应答。
// 重新核验用短请求启动、状态轮询；许可只在核验完成后签发。
type CleanupCheckResult struct {
	State  string         `json:"state"`
	OpID   string         `json:"opId,omitempty"`
	Permit *CleanupPermit `json:"permit,omitempty"`
}

// CleanupSummary 是批次清理计数（两个结论分开显示）。
type CleanupSummary struct {
	Deleted  int  `json:"deleted"`
	Retained int  `json:"retained"`
	Unknown  int  `json:"unknown"`
	Kept     int  `json:"kept"`
	Complete bool `json:"complete"`
}
