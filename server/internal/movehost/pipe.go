package movehost

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"regexp"
	"strings"
)

var sidPattern = regexp.MustCompile(`^S-1-[0-9]+(-[0-9]+)*$`)

// validSIDFormat 只做格式校验（防 SDDL 注入），跨平台可用。
// Windows 实现另做系统往返校验。
func validSIDFormat(sid string) bool { return sidPattern.MatchString(sid) }

// PipeName 由数据目录派生确定性管道名（不含秘密与用户信息）。
// 管理器读取数据目录的 host.json 定位管道；名称本身不可猜测业务内容。
func PipeName(dataDir string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(dataDir))))
	return `\\.\pipe\liteplay-move-` + hex.EncodeToString(sum[:4])
}
