package main

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// 挂载实例 ID 与设备号一起比较。相同路径、相同设备重新挂载也必须重启助手。
func moveMount(dev string) string {
	raw, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return ""
	}
	var id string
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 10 || fields[4] != "/run/liteplay-samba/disk" {
			continue
		}
		if id != "" || fields[2] != dev || fields[3] != "/" || !strings.Contains(","+fields[5]+",", ",rw,") ||
			!(strings.Contains(line, " - ext4 ") || strings.Contains(line, " - ntfs3 ")) {
			return ""
		}
		id = fields[0]
	}
	return id
}

func runMoveReceiver() error {
	if os.Geteuid() == 0 {
		return errMoveFrame
	}
	conn, err := inheritedMoveConn()
	if err != nil {
		return err
	}
	defer conn.Close()
	dev := os.Getenv("LITEPLAY_MOVE_DEV")
	volume := os.Getenv("LITEPLAY_MOVE_UUID")
	scope := os.Getenv("LITEPLAY_MOVE_SHARE")
	if volume == "" || filepath.Base(volume) != volume || (scope != "media" && scope != "whole") {
		return errMoveFrame
	}
	root := "/run/liteplay-samba/disk"
	if scope == "media" {
		root += "/Media"
	}
	mount := moveMount(dev)
	initial, err := os.Lstat(root)
	if err != nil || !initial.IsDir() || mount == "" {
		return errMoveFrame
	}
	valid := func() bool {
		info, err := os.Lstat(root)
		if err != nil || !os.SameFile(initial, info) || moveMount(dev) != mount {
			return false
		}
		d := uint64(info.Sys().(*syscall.Stat_t).Dev)
		return fmt.Sprintf("%d:%d", unix.Major(d), unix.Minor(d)) == dev
	}
	if !valid() {
		return errMoveFrame
	}
	// 监督进程预先指定私有数据目录为工作目录。助手不读取管理面密钥。
	dir, err := os.Getwd()
	if err != nil {
		return errMoveFrame
	}
	m, err := newMoveService(root, dir, strings.ToLower(volume), "媒体盘", "")
	if err != nil {
		return errMoveFrame
	}
	defer m.close()
	m.sink.SetMountProbe(valid)
	m.sink.StartStagingMaintenance()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, os.Interrupt)
	defer signal.Stop(stop)
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-stop:
			conn.Close()
		case <-done:
		}
	}()
	return serveMoveBridge(conn, m, valid)
}
