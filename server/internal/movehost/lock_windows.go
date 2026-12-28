//go:build windows

package movehost

import (
	"errors"

	"golang.org/x/sys/windows"
)

// instanceLock 用无共享模式的文件句柄独占数据目录。
// 进程退出（含崩溃）时系统自动释放，不留陈旧锁。
type instanceLock struct {
	h windows.Handle
}

func acquireLock(path string) (*instanceLock, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		0, // 不共享：第二个宿主立即失败
		nil, windows.CREATE_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, errors.New("已有 LitePlay 搬移宿主在运行（数据目录被独占锁定）")
	}
	return &instanceLock{h: h}, nil
}

func (l *instanceLock) release() error {
	if l == nil || l.h == windows.InvalidHandle {
		return nil
	}
	err := windows.CloseHandle(l.h)
	l.h = windows.InvalidHandle
	return err
}
