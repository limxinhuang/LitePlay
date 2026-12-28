//go:build !linux && !darwin

package main

import "os"

// 这些系统不支持 -volume-uuid，因此不能启用整盘模式。
func sameDevice(a, b os.FileInfo) bool { return true }
