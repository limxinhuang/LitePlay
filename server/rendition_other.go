//go:build !linux

package main

import (
	"os"
	"os/exec"
)

func (q *renditions) outputFree(_ *os.File) int64 { return q.free() }

func hardwareEncoder() bool                { return false }
func setupWorker(*exec.Cmd)                {}
func lowerPriority(*os.Process)            {}
func suspendWorker(*os.Process, bool) bool { return false }
