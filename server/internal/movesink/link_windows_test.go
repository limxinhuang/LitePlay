//go:build windows

package movesink

import (
	"os"
	"os/exec"
	"testing"
)

// makeDirLink 优先普通符号链接；无权限时创建目录联接（与播放侧测试一致）。
func makeDirLink(t testing.TB, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err == nil {
		return
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		"New-Item -ItemType Junction -Path $env:LP_LINK -Target $env:LP_TARGET -ErrorAction Stop | Out-Null")
	cmd.Env = append(os.Environ(), "LP_LINK="+link, "LP_TARGET="+target)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("无法创建符号链接或联接: %v %s", err, out)
	}
}
