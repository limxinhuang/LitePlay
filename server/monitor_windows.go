package main

import (
	"context"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel       = windows.NewLazySystemDLL("kernel32.dll")
	systemTimes  = kernel.NewProc("GetSystemTimes")
	memoryStatus = kernel.NewProc("GlobalMemoryStatusEx")
)

func (m *hostMonitor) read(context.Context) hostStats {
	var stats hostStats
	var idle, kernelTime, userTime uint64
	if ok, _, _ := systemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernelTime)), uintptr(unsafe.Pointer(&userTime))); ok != 0 {
		stats.CPU = m.usage(kernelTime+userTime, idle)
	}
	var mem struct {
		Length, Load                                                     uint32
		Total, Available, Page, FreePage, Virtual, FreeVirtual, Extended uint64
	}
	mem.Length = uint32(unsafe.Sizeof(mem))
	if ok, _, _ := memoryStatus.Call(uintptr(unsafe.Pointer(&mem))); ok != 0 {
		stats.Memory, stats.Available = mem.Total, mem.Available
	}
	return stats
}
