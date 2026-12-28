package main

import (
	"os"

	"golang.org/x/sys/windows"
)

func diskSpace(root *os.Root) (total, free uint64) {
	path, err := windows.UTF16PtrFromString(root.Name())
	if err != nil || windows.GetDiskFreeSpaceEx(path, nil, &total, &free) != nil {
		return 0, 0
	}
	return total, free
}
