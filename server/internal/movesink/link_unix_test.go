//go:build !windows

package movesink

import (
	"os"
	"testing"
)

func makeDirLink(t testing.TB, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("无法创建符号链接: %v", err)
	}
}
