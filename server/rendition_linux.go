package main

import (
	"golang.org/x/sys/unix"
	"os"
	"os/exec"
	"syscall"
)

func (q *renditions) outputFree(f *os.File) int64 {
	var stat unix.Statfs_t
	if unix.Fstatfs(int(f.Fd()), &stat) != nil {
		return 0
	}
	return int64(stat.Bavail) * int64(stat.Bsize)
}

func hardwareEncoder() bool {
	st, err := os.Stat("/dev/video11")
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}
func setupWorker(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
func lowerPriority(p *os.Process) { _ = syscall.Setpriority(syscall.PRIO_PROCESS, p.Pid, 15) }
func suspendWorker(p *os.Process, pause bool) bool {
	if pause {
		return p.Signal(syscall.SIGSTOP) == nil
	}
	return p.Signal(syscall.SIGCONT) == nil
}
