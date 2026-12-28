// Package moveproto 定义 Windows 发送端与树莓派接收端共享的搬移协议：
// 版本、错误码、冻结清单的规范序列化、绑定文件格式与请求限制。
// 本包只做数据建模与校验，不包含任何平台文件操作。
package moveproto

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

const Version = 1
const Root = "/move/v1"

// 首版资源限制（设计 §3.1）。能力响应必须公布实际限制。
const (
	MaxBatchFiles   = 100
	MaxControlBytes = 256 << 10
	MaxDirPage      = 200
	MaxPathDepth    = 64
	MaxNameBytes    = 255
	MaxBindingBytes = 16 << 10
	DefaultChunk    = 512 << 10
	MinChunk        = 64 << 10
	MaxChunk        = 4 << 20
)

// VideoExtensions 与 server/media.go 的媒体类型表保持一致（小写、含点）。
// 接收端预检按此拒绝非视频扩展名；实施时两处必须同步修改。
var VideoExtensions = []string{
	".mkv", ".mp4", ".m4v", ".webm", ".avi", ".mov",
	".ts", ".m2ts", ".mpg", ".mpeg", ".wmv", ".flv",
}

// IsVideoName 报告名称是否属于支持的媒体类型（大小写不敏感）。
func IsVideoName(name string) bool {
	i := strings.LastIndexByte(name, '.')
	if i < 0 {
		return false
	}
	ext := strings.ToLower(name[i:])
	for _, e := range VideoExtensions {
		if ext == e {
			return true
		}
	}
	return false
}

// Code 是机器可读错误码（设计 §3.5）。OK 表示成功。
type Code string

const (
	OK               Code = "OK"
	Invalid          Code = "INVALID"
	SizeLimit        Code = "SIZE_LIMIT"
	OffsetConflict   Code = "OFFSET_CONFLICT"
	AuthExpired      Code = "AUTH_EXPIRED"
	Revoked          Code = "REVOKED"
	PinChanged       Code = "PIN_CHANGED"
	Denied           Code = "DENIED"
	VolumeChanged    Code = "VOLUME_CHANGED"
	Offline          Code = "OFFLINE"
	DirChanged       Code = "DIR_CHANGED"
	PlaybackBusy     Code = "PLAYBACK_BUSY"
	Busy             Code = "BUSY"
	Quota            Code = "QUOTA"
	NameConflict     Code = "NAME_CONFLICT"
	ManifestConflict Code = "MANIFEST_CONFLICT"
	HashMismatch     Code = "HASH_MISMATCH"
	SyncFailed       Code = "SYNC_FAILED"
	NoSpace          Code = "NO_SPACE"
	SourceChanged    Code = "SOURCE_CHANGED"
	SourceBusy       Code = "SOURCE_BUSY"
	DeleteDenied     Code = "DELETE_DENIED"
	CleanupUncertain Code = "CLEANUP_UNCERTAIN"
	Retryable        Code = "RETRYABLE"
)

// SafeMessage 返回面向用户的安全中文说明，不含路径、令牌或片名。
func (c Code) SafeMessage() string {
	switch c {
	case OK:
		return "成功"
	case Invalid:
		return "请求参数不合法"
	case SizeLimit:
		return "超出大小限制"
	case OffsetConflict:
		return "偏移与已确认进度冲突，请先查询状态"
	case AuthExpired:
		return "授权已过期，请重新绑定"
	case Revoked:
		return "授权已被撤销"
	case PinChanged:
		return "家庭端点证书已变化，请重新核对绑定"
	case Denied:
		return "没有执行该操作的权限"
	case VolumeChanged:
		return "目标卷已变化，任务已冻结"
	case Offline:
		return "目标硬盘离线"
	case DirChanged:
		return "目标目录已变化，请重新选择"
	case PlaybackBusy:
		return "播放优先，稍后重试"
	case Busy:
		return "接收端忙，稍后重试"
	case Quota:
		return "本月搬移额度不足"
	case NameConflict:
		return "目标存在同名文件，不会覆盖"
	case ManifestConflict:
		return "清单与已登记批次不一致"
	case HashMismatch:
		return "内容校验不一致"
	case SyncFailed:
		return "持久化失败"
	case NoSpace:
		return "目标空间不足"
	case SourceChanged:
		return "源文件已变化"
	case SourceBusy:
		return "源文件被占用"
	case DeleteDenied:
		return "没有删除权限"
	case CleanupUncertain:
		return "清理状态不能确定，需要人工复核"
	case Retryable:
		return "临时不可用，请先查询状态再重试"
	}
	return "未知状态"
}

// ManifestFile 是冻结清单中的单个文件。Name 只是目标叶文件名，
// 不是身份；身份由 FileID、长度与完整 SHA-256 构成。
type ManifestFile struct {
	FileID string `json:"fileId"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Order  int    `json:"order"`
}

// Manifest 是公开清单：只含批次、目标身份、文件集合与顺序。
// 不包含 Windows 绝对路径、SID、句柄值或下载器信息。
type Manifest struct {
	Protocol int            `json:"protocol"`
	BatchID  string         `json:"batchId"`
	VolumeID string         `json:"volumeId"`
	DirID    string         `json:"dirId"`
	Files    []ManifestFile `json:"files"`
}

// CanonicalBytes 用固定字段顺序生成规范 JSON（不转义 HTML、不重排）。
// 发送方保存实际发送的字节并求摘要；接收方按原样保存，不得重新格式化。
func (m Manifest) CanonicalBytes() ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(m); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// Digest 是规范字节的 SHA-256 十六进制。摘要只用于内容比对，
// 授权由独立凭据和受信通道提供。
func (m Manifest) Digest() (string, error) {
	b, err := m.CanonicalBytes()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// DigestBytes 对已冻结的原始清单字节求摘要。
func DigestBytes(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// PreflightDigest 绑定预检版本到目标目录与冻结的名称/长度/顺序集合。
// 两端用同一规范序列化计算；哈希在预检后才产生，不参与此摘要。
func PreflightDigest(dirID string, files []ManifestFile) (string, error) {
	type pfFile struct {
		Name  string `json:"name"`
		Size  int64  `json:"size"`
		Order int    `json:"order"`
	}
	type pf struct {
		DirID string   `json:"dirId"`
		Files []pfFile `json:"files"`
	}
	p := pf{DirID: dirID, Files: []pfFile{}}
	for _, f := range files {
		p.Files = append(p.Files, pfFile{f.Name, f.Size, f.Order})
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(p); err != nil {
		return "", err
	}
	return DigestBytes(bytes.TrimRight(buf.Bytes(), "\n")), nil
}

var idPattern = func(s string) bool {
	if len(s) < 16 || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// ValidName 校验单个叶文件名：拒绝路径分隔符、点段、控制字符、
// 盘符、后缀点或空格、Windows 保留名与备用数据流语法。
// 支持中文、空格、括号和合法 Unicode；规范化只用于比较。
func ValidName(name string) bool {
	if name == "" || len(name) > MaxNameBytes || !utf8.ValidString(name) {
		return false
	}
	if strings.ContainsAny(name, "/\\\x00:") || strings.Contains(name, "..") {
		return false
	}
	if name == "." || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	base := strings.ToUpper(name)
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	switch base {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return false
	}
	return true
}

// Validate 检查清单结构与资源限制。不校验目标是否存在（那是预检职责）。
func (m Manifest) Validate() error {
	if m.Protocol != Version {
		return errors.New("协议版本不符")
	}
	if !idPattern(m.BatchID) || !idPattern(m.VolumeID) || !idPattern(m.DirID) {
		return errors.New("标识格式不符")
	}
	if len(m.Files) == 0 || len(m.Files) > MaxBatchFiles {
		return errors.New("文件数量超出限制")
	}
	seenFile := make(map[string]bool, len(m.Files))
	seenName := make(map[string]bool, len(m.Files))
	var total int64
	for i, f := range m.Files {
		if f.Order != i {
			return errors.New("清单顺序必须冻结")
		}
		if !idPattern(f.FileID) || seenFile[f.FileID] {
			return errors.New("文件标识重复或格式不符")
		}
		seenFile[f.FileID] = true
		if !ValidName(f.Name) {
			return errors.New("文件名不合法")
		}
		key := FoldName(f.Name)
		if seenName[key] {
			return errors.New("批内重名")
		}
		seenName[key] = true
		if f.Size <= 0 {
			return errors.New("拒绝零字节或负长度")
		}
		if len(f.SHA256) != 64 {
			return errors.New("摘要格式不符")
		}
		if _, err := hex.DecodeString(f.SHA256); err != nil {
			return errors.New("摘要格式不符")
		}
		if f.Size > 1<<62 || total > 1<<62-f.Size {
			return errors.New("长度溢出")
		}
		total += f.Size
	}
	return nil
}

// FoldName 生成保守冲突比较键：大小写折叠。仅用于比较，不擅改显示名。
// 实际文件系统语义（NTFS 大小写不敏感、ext4 敏感）由接收端按卷能力补充。
func FoldName(name string) string {
	return strings.ToLower(name)
}

// ParseManifest 严格解析清单字节：拒绝未知字段与多余内容。
func ParseManifest(raw []byte) (Manifest, error) {
	var m Manifest
	if len(raw) > MaxControlBytes {
		return m, errors.New("清单超出限制")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return m, err
	}
	if dec.Decode(new(any)) != io.EOF {
		return m, errors.New("清单含多余内容")
	}
	return m, m.Validate()
}

// Binding 是一次性绑定文件 .lpmove 的内容。只含兑换所需材料，
// 严禁携带 broker 凭据、播放令牌、私钥、本机路径或自动执行清单。
type Binding struct {
	Protocol    int    `json:"protocol"`
	Instance    string `json:"instance"`
	RelayHost   string `json:"relayHost"`
	RelayPort   int    `json:"relayPort"`
	Certificate string `json:"certificate"` // 家庭端点公开证书 DER 的 base64
	Enrollment  string `json:"enrollment"`
	Secret      string `json:"secret"` // 一次性 32 字节秘密的 base64
	Expires     int64  `json:"expires"`
	Alias       string `json:"alias"` // 仅供展示的范围别名
	Fingerprint string `json:"fingerprint"`
}

// Fingerprint 计算证书 DER 的短指纹（SHA-256 前 8 字节，十六进制分组），
// 供用户经独立渠道与家庭页对照。
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	h := hex.EncodeToString(sum[:8])
	return strings.ToUpper(h[:4] + "-" + h[4:8] + "-" + h[8:12] + "-" + h[12:16])
}

// ParseBinding 严格解析并校验绑定文件。now 为当前 Unix 毫秒。
func ParseBinding(raw []byte, now int64) (Binding, error) {
	var b Binding
	if len(raw) == 0 || len(raw) > MaxBindingBytes {
		return b, errors.New("绑定文件大小不符")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return b, err
	}
	if dec.Decode(new(any)) != io.EOF {
		return b, errors.New("绑定文件含多余内容")
	}
	if b.Protocol != Version || !idPattern(b.Instance) || !idPattern(b.Enrollment) {
		return b, errors.New("绑定字段格式不符")
	}
	if b.RelayPort != 7099 && b.RelayPort != 18083 && b.RelayPort != 18093 {
		return b, errors.New("端点端口不符")
	}
	if b.Expires <= now {
		return b, errors.New("绑定已过期")
	}
	der, err := base64.StdEncoding.DecodeString(b.Certificate)
	if err != nil || len(der) == 0 {
		return b, errors.New("证书编码不符")
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil || cert.IsCA {
		return b, errors.New("证书无效")
	}
	if err := cert.VerifyHostname(b.RelayHost); err != nil {
		return b, errors.New("证书与端点不符")
	}
	if Fingerprint(der) != b.Fingerprint {
		return b, errors.New("指纹不符")
	}
	secret, err := base64.StdEncoding.DecodeString(b.Secret)
	if err != nil || len(secret) != 32 {
		return b, errors.New("秘密长度不符")
	}
	if len([]rune(b.Alias)) > 64 {
		return b, errors.New("别名过长")
	}
	return b, nil
}

// Envelope 是控制响应的通用外壳。业务字段由各操作附加。
type Envelope struct {
	RequestID    string `json:"requestId"`
	Code         Code   `json:"code"`
	State        string `json:"state,omitempty"`
	Revision     int64  `json:"revision,omitempty"`
	Message      string `json:"message,omitempty"`
	RetryAfterMs int64  `json:"retryAfterMs,omitempty"`
}

// Fail 构造失败外壳。消息只使用安全说明。
func Fail(requestID string, code Code, retryAfterMs int64) Envelope {
	return Envelope{RequestID: requestID, Code: code, Message: code.SafeMessage(), RetryAfterMs: retryAfterMs}
}

// DecodeStrict 严格解码控制体：限长、拒绝未知字段与多余内容。
func DecodeStrict(raw []byte, v any) error {
	if len(raw) > MaxControlBytes {
		return fmt.Errorf("控制体超出限制")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("控制体含多余内容")
	}
	return nil
}
