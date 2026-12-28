//go:build linux

package movesink

import (
	"os"

	"golang.org/x/sys/unix"
)

// renameNoReplace 在同一卷内执行不覆盖重命名（EXT4 / NTFS3 等）。
func renameNoReplace(oldPath, newPath string) error {
	return unix.Renameat2(unix.AT_FDCWD, oldPath, unix.AT_FDCWD, newPath, unix.RENAME_NOREPLACE)
}

// syncDir 持久化目录项（新建、重命名后调用）。
func syncDir(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return unix.Fsync(int(f.Fd()))
}
