//go:build unix

package movesink

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

func realPath(path string) (string, error) { return filepath.EvalSymlinks(path) }

func fileKey(_ *os.File, info os.FileInfo) (string, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", os.ErrInvalid
	}
	return fmt.Sprintf("%x:%x", stat.Dev, stat.Ino), nil
}

func deviceOf(info os.FileInfo) string {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%x", stat.Dev)
}

func rootDevice(root *os.Root) (string, error) {
	info, err := root.Stat(".")
	if err != nil {
		return "", err
	}
	return deviceOf(info), nil
}

func sameDevice(a, b os.FileInfo) bool {
	sa, aok := a.Sys().(*syscall.Stat_t)
	sb, bok := b.Sys().(*syscall.Stat_t)
	return aok && bok && sa.Dev == sb.Dev
}

func freeSpace(path string) (int64, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return 0, err
	}
	return int64(stat.Bavail) * int64(stat.Bsize), nil
}

// volumeSpace 返回可用与总容量（字节）。
func volumeSpace(path string) (int64, int64, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return 0, 0, err
	}
	return int64(stat.Bavail) * int64(stat.Bsize), int64(stat.Blocks) * int64(stat.Bsize), nil
}

// renameNoReplace 与 syncDir 按平台实现：Linux 用 renameat2(RENAME_NOREPLACE)，
// macOS 用 renamex_np(RENAME_EXCL)。内核不支持时直接报错，
// 绝不回退到“先检查后覆盖”的竞态实现。

// nlinkOf 返回硬链接数。错误时返回 0（调用方按异常处理）。
func nlinkOf(root *os.Root, rel string) int64 {
	li, err := root.Lstat(filepath.FromSlash(rel))
	if err != nil {
		return 0
	}
	stat, ok := li.Sys().(*syscall.Stat_t)
	if !ok {
		return 0
	}
	return int64(stat.Nlink)
}
