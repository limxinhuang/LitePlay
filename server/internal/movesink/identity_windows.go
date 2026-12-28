//go:build windows

package movesink

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// realPath 通过已打开句柄取得最终路径，消除联接与短文件名别名。
func realPath(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	buf := make([]uint16, 512)
	for {
		n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return "", err
		}
		if n >= uint32(len(buf)) {
			buf = make([]uint16, n+1)
			continue
		}
		result := windows.UTF16ToString(buf[:n])
		if rest, ok := strings.CutPrefix(result, `\\?\UNC\`); ok {
			return `\\` + rest, nil
		}
		return strings.TrimPrefix(result, `\\?\`), nil
	}
}

func fileKey(f *os.File, _ os.FileInfo) (string, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x:%x:%x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow), nil
}

// rootDevice 通过根句柄读取卷序列号。卸载后同名空目录位于系统盘，
// 卷序列号不同，据此拒绝把 SD 卡当成媒体盘。
func rootDevice(root *os.Root) (string, error) {
	f, err := root.Open(".")
	if err != nil {
		return "", err
	}
	defer f.Close()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", info.VolumeSerialNumber), nil
}

func sameDevice(a, b os.FileInfo) bool {
	// Windows 的联接与符号链接在 Lstat 门禁处已被拒绝（非常规目录）；
	// 跨卷身份由 rootDevice 与 fileKey 中的卷序列号核对。
	return true
}

func freeSpace(path string) (int64, error) {
	free, _, err := volumeSpace(path)
	return free, err
}

// volumeSpace 返回可用与总容量（字节）。
func volumeSpace(path string) (int64, int64, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, err
	}
	var freeAvailable, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &freeAvailable, &total, &totalFree); err != nil {
		return 0, 0, err
	}
	return int64(freeAvailable), int64(total), nil
}

// renameNoReplace 用 MoveFileExW flags=0：目标存在即失败，不覆盖。
func renameNoReplace(oldPath, newPath string) error {
	from, err := windows.UTF16PtrFromString(oldPath)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(newPath)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, 0)
}

// syncDir 在 Windows 上为空操作：NTFS 元数据日志保证目录项持久化，
// 目录句柄不支持 FlushFileBuffers（返回 ACCESS_DENIED）。Linux 侧用 fsync。
func syncDir(path string) error { return nil }

// nlinkOf 通过句柄读取硬链接数。错误时返回 0。
func nlinkOf(root *os.Root, rel string) int64 {
	f, err := root.Open(filepath.FromSlash(rel))
	if err != nil {
		return 0
	}
	defer f.Close()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return 0
	}
	return int64(info.NumberOfLinks)
}
