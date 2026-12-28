//go:build !windows

package movehost

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// instanceLock 在非 Windows 平台用 pidfile 模拟独占（仅供开发测试；
// 生产宿主只在 Windows 运行）。陈旧锁按进程存活判断清理一次。
type instanceLock struct {
	path string
}

func acquireLock(path string) (*instanceLock, error) {
	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			f.WriteString(strconv.Itoa(os.Getpid()))
			f.Close()
			return &instanceLock{path: path}, nil
		}
		if !os.IsExist(err) {
			return nil, err
		}
		raw, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil, errors.New("数据目录锁定状态不可读")
		}
		pid, perr := strconv.Atoi(strings.TrimSpace(string(raw)))
		if perr != nil || pid <= 0 {
			return nil, errors.New("锁文件损坏，请确认无宿主运行后手动清理")
		}
		if kerr := syscall.Kill(pid, 0); kerr == nil || kerr == syscall.EPERM {
			return nil, errors.New("已有 LitePlay 搬移宿主在运行（数据目录被独占锁定）")
		}
		os.Remove(path)
	}
	return nil, errors.New("无法取得数据目录独占锁")
}

func (l *instanceLock) release() error {
	if l == nil {
		return nil
	}
	return os.Remove(l.path)
}
