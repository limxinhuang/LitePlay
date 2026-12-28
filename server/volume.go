package main

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// 卸载后挂载目录可能仍然存在，按打开的根句柄核对卷身份。
type volumeGuard struct {
	expected    string
	linuxDevice func(string) (uint64, error)
	mu          sync.Mutex
	last        string
	validUntil  time.Time
}

var uuidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var shortUUID = regexp.MustCompile(`(?i)^([0-9a-f]{4}-[0-9a-f]{4}|[0-9a-f]{16})$`)

func (g *volumeGuard) configure(uuid string) error {
	if uuid != "" {
		switch runtime.GOOS {
		case "darwin":
			if !uuidPattern.MatchString(uuid) {
				return errors.New("请使用 macOS 外接卷的完整 UUID")
			}
		case "linux":
			if !uuidPattern.MatchString(uuid) && !shortUUID.MatchString(uuid) {
				return errors.New("请使用 lsblk 显示的文件系统 UUID")
			}
		default:
			return errors.New("仅 macOS 和 Linux 支持 -volume-uuid")
		}
	}
	g.expected = uuid
	return nil
}

func (g *volumeGuard) matches(mount, identity string, lookup func() string) bool {
	if !strings.HasPrefix(mount, "/Volumes/") || mount == "/Volumes/" {
		g.invalidate()
		return false
	}
	if g.expected == "" {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.last == identity && time.Now().Before(g.validUntil) {
		return true
	}
	g.last = ""
	g.validUntil = time.Time{}
	if !strings.EqualFold(lookup(), g.expected) {
		return false
	}
	g.last = identity
	g.validUntil = time.Now().Add(3 * time.Second)
	return true
}

func (g *volumeGuard) invalidate() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.last = ""
	g.validUntil = time.Time{}
}

func readVolumeUUID(device string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	plist, err := exec.CommandContext(ctx, "/usr/sbin/diskutil", "info", "-plist", device).Output()
	if err != nil {
		return ""
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/plutil", "-extract", "VolumeUUID", "raw", "-o", "-", "-")
	cmd.Stdin = bytes.NewReader(plist)
	b, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
