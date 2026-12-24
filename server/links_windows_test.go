package main

import (
	"os"
	"os/exec"
	"testing"

	"golang.org/x/sys/windows"
)

const errPrivilegeNotHeld = windows.ERROR_PRIVILEGE_NOT_HELD

func TestJunctionEscape(t *testing.T) {
	testLinkDirectory(t, func(target, link string) error {
		cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
			"New-Item -ItemType Junction -Path $env:LP_LINK -Target $env:LP_TARGET -ErrorAction Stop | Out-Null")
		cmd.Env = append(os.Environ(), "LP_LINK="+link, "LP_TARGET="+target)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Log(string(out))
			return err
		}
		return nil
	})
}
