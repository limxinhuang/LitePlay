//go:build unix

package main

import (
	"os"
	"testing"
)

var errPrivilegeNotHeld = os.ErrPermission

func TestDirectorySymlinkEscape(t *testing.T) {
	testLinkDirectory(t, os.Symlink)
}
