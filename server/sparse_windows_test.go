package main

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func sparse(t *testing.T, f *os.File) {
	var n uint32
	check(t, windows.DeviceIoControl(windows.Handle(f.Fd()), windows.FSCTL_SET_SPARSE, nil, 0, nil, 0, &n, nil))
}
