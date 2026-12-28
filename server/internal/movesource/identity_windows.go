//go:build windows

package movesource

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"

	"liteplay/server/internal/moveproto"
)

// Windows 受控句柄原语（契约 5.3）：读取、属性检查与删除权限，
// 打开时排除并发写与删除共享；删除标记在同一受控句柄上完成，
// 防止“校验 A，按旧路径删除 B”。不使用关闭即删除标志。

var (
	modkernel32          = windows.NewLazySystemDLL("kernel32.dll")
	procFindFirstStreamW = modkernel32.NewProc("FindFirstStreamW")
	procFindNextStreamW  = modkernel32.NewProc("FindNextStreamW")
)

// fileIDInfo 对应 FILE_ID_INFO（FileIdInfo 类）。
type fileIDInfo struct {
	VolumeSerialNumber uint64
	FileID             [16]byte
}

// fileDispositionInfo 对应 FILE_DISPOSITION_INFO（BOOLEAN 为单字节）。
type fileDispositionInfo struct {
	DeleteFile byte
}

// win32FindStreamData 对应 WIN32_FIND_STREAM_DATA（MAX_PATH+36 个 WCHAR）。
type win32FindStreamData struct {
	Size       int64
	StreamName [296]uint16
}

// openControlled 打开受控句柄：GENERIC_READ|DELETE|READ_CONTROL，
// 仅 FILE_SHARE_READ（排除写与删除共享），不跟随重解析点。
// 持有期间他人无法写入、改名、删除或替换该对象（D12）。
func openControlled(path string) (uintptr, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateFile(p,
		windows.GENERIC_READ|windows.DELETE|windows.READ_CONTROL,
		windows.FILE_SHARE_READ,
		nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return 0, err
	}
	return uintptr(h), nil
}

func closeControlled(h uintptr) {
	_ = windows.CloseHandle(windows.Handle(h))
}

// identityOfHandle 从句柄读取对象身份，并经路径补全真实父目录身份。
// 文件系统不提供稳定对象 ID（如 FAT32）时 FileIdInfo 失败，
// 搬移冻结直接拒绝（D18 同源保守策略）。
func identityOfHandle(h uintptr, path string) (sourceIdentity, error) {
	var id sourceIdentity
	var fi fileIDInfo
	if err := windows.GetFileInformationByHandleEx(windows.Handle(h), windows.FileIdInfo,
		(*byte)(unsafe.Pointer(&fi)), uint32(unsafe.Sizeof(fi))); err != nil {
		return id, fmt.Errorf("文件系统不支持对象身份: %w", err)
	}
	var bh windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(h), &bh); err != nil {
		return id, err
	}
	id.Volume = fi.VolumeSerialNumber
	id.Object = fi.FileID
	id.Size = int64(bh.FileSizeHigh)<<32 | int64(bh.FileSizeLow)
	id.ModTime = bh.LastWriteTime.Nanoseconds()
	id.Nlink = bh.NumberOfLinks
	id.Attrs = bh.FileAttributes
	pid, pattrs, err := parentIdentity(path)
	if err != nil {
		return id, err
	}
	id.Parent, id.ParentAttrs = pid, pattrs
	return id, nil
}

// parentIdentity 快照真实父目录的对象 ID 与属性（不跟随重解析点）。
func parentIdentity(path string) ([16]byte, uint32, error) {
	var zero [16]byte
	p, err := windows.UTF16PtrFromString(filepath.Dir(path))
	if err != nil {
		return zero, 0, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return zero, 0, err
	}
	defer windows.CloseHandle(h)
	var fi fileIDInfo
	if err := windows.GetFileInformationByHandleEx(h, windows.FileIdInfo,
		(*byte)(unsafe.Pointer(&fi)), uint32(unsafe.Sizeof(fi))); err != nil {
		return zero, 0, err
	}
	var bh windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &bh); err != nil {
		return zero, 0, err
	}
	return fi.FileID, bh.FileAttributes, nil
}

// checkNoADS 枚举备用数据流：只允许默认 ::$DATA。持有受控句柄期间
// 他人无法新增流（写共享被排除），屏障期检查一次即充分。
func checkNoADS(path string) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	var data win32FindStreamData
	h, _, e := procFindFirstStreamW.Call(uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&data)), 0)
	if h == uintptr(windows.InvalidHandle) {
		if e == windows.ERROR_HANDLE_EOF {
			return nil
		}
		return fmt.Errorf("数据流检查失败: %w", e)
	}
	defer windows.FindClose(windows.Handle(h))
	for {
		if windows.UTF16ToString(data.StreamName[:]) != "::$DATA" {
			return errors.New("源文件含额外数据流")
		}
		var next win32FindStreamData
		r, _, e2 := procFindNextStreamW.Call(h, uintptr(unsafe.Pointer(&next)))
		if r == 0 {
			if e2 == windows.ERROR_HANDLE_EOF {
				return nil
			}
			return fmt.Errorf("数据流枚举失败: %w", e2)
		}
		data = next
	}
}

// hashControlled 经同一受控句柄流式计算全哈希，内存与文件大小无关。
func hashControlled(ctx context.Context, h uintptr, size int64) (string, error) {
	sum := sha256.New()
	buf := make([]byte, 1<<20)
	var done int64
	for done < size {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n := int64(len(buf))
		if size-done < n {
			n = size - done
		}
		var got uint32
		if err := windows.ReadFile(windows.Handle(h), buf[:n], &got, nil); err != nil {
			return "", err
		}
		if got == 0 {
			return "", errors.New("源文件读取提前结束")
		}
		sum.Write(buf[:got])
		done += int64(got)
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// snapshotAndHash 冻结搬移源：受控句柄下核验普通文件、单链接、
// 非重解析点、父目录身份与数据流，再经句柄全哈希。任一不满足即拒绝。
func snapshotAndHash(ctx context.Context, path string) (sourceIdentity, string, error) {
	var id sourceIdentity
	h, err := openControlled(path)
	if err != nil {
		return id, "", err
	}
	defer closeControlled(h)
	id, err = identityOfHandle(h, path)
	if err != nil {
		return id, "", err
	}
	if id.Attrs&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		return id, "", errors.New("源文件不是普通文件")
	}
	if id.Nlink != 1 {
		return id, "", errors.New("源文件存在硬链接")
	}
	if id.ParentAttrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return id, "", errors.New("源父目录是重解析点")
	}
	if err := checkNoADS(path); err != nil {
		return id, "", err
	}
	sum, err := hashControlled(ctx, h, id.Size)
	if err != nil {
		return id, "", err
	}
	// 哈希后再核身份：捕捉哈希期间的任何变化。
	after, err := identityOfHandle(h, path)
	if err != nil || after != id {
		return id, "", &Error{Code: moveproto.SourceChanged, Message: moveproto.SourceChanged.SafeMessage()}
	}
	return id, sum, nil
}

// deleteByHandle 在同一受控句柄上设置删除标记（FileDispositionInfo）。
// 实际删除发生在最后一个句柄关闭时；预检阶段绝不使用关闭即删除标志。
func deleteByHandle(h uintptr) error {
	d := fileDispositionInfo{DeleteFile: 1}
	return windows.SetFileInformationByHandle(windows.Handle(h), windows.FileDispositionInfo,
		(*byte)(unsafe.Pointer(&d)), uint32(unsafe.Sizeof(d)))
}

// probePath 核实原对象状态：gone=路径无对象；same=原对象仍在；
// different=同路径已是新对象（绝不触碰，D16）。
func probePath(path string, want sourceIdentity) (string, error) {
	h, err := openControlled(path)
	if err != nil {
		if isNotExistErr(err) {
			return "gone", nil
		}
		return "", err
	}
	defer closeControlled(h)
	id, err := identityOfHandle(h, path)
	if err != nil {
		return "", err
	}
	if id.Volume == want.Volume && id.Object == want.Object {
		return "same", nil
	}
	return "different", nil
}

func isNotExistErr(err error) bool {
	return errors.Is(err, windows.ERROR_FILE_NOT_FOUND) ||
		errors.Is(err, windows.ERROR_PATH_NOT_FOUND) || os.IsNotExist(err)
}
