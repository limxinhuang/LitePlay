package main

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// 使用 udev 提供的链接，不打开块设备，不轮询或调用磁盘探测工具。
func deviceForUUID(uuid string) (uint64, error) {
	var device unix.Stat_t
	if err := unix.Stat("/dev/disk/by-uuid/"+uuid, &device); err != nil {
		return 0, err
	}
	if device.Mode&unix.S_IFMT != unix.S_IFBLK {
		return 0, os.ErrInvalid
	}
	return uint64(device.Rdev), nil
}

func (g *volumeGuard) accept(root *os.Root) bool {
	if g.expected == "" {
		return true
	}
	lookup := g.linuxDevice
	if lookup == nil {
		lookup = deviceForUUID
	}
	device, err := lookup(g.expected)
	if err != nil {
		return false
	}
	// 从已经打开的根目录取设备号，避免重新按路径查找造成挂载切换竞态。
	info, err := root.Stat(".")
	if err != nil {
		return false
	}
	return uint64(info.Sys().(*syscall.Stat_t).Dev) == device
}
