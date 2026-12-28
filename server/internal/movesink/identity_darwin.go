//go:build darwin

package movesink

import (
	"os"

	"golang.org/x/sys/unix"
)

// renameNoReplace 用 renamex_np(RENAME_EXCL) 执行不覆盖重命名（APFS / HFS+）。
// 目标已存在时返回 EEXIST，不做竞态的“先检查后覆盖”。
func renameNoReplace(oldPath, newPath string) error {
	return unix.RenamexNp(oldPath, newPath, unix.RENAME_EXCL)
}

// syncDir 持久化目录项。macOS 搬移接收端非部署目标，行为待实机验证；
// 同步失败时显式报错，不静默降级。
func syncDir(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return unix.Fsync(int(f.Fd()))
}
