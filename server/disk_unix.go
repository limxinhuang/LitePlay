//go:build linux || darwin

package main

import (
	"os"

	"golang.org/x/sys/unix"
)

func diskSpace(root *os.Root) (total, free uint64) {
	dir, err := root.Open(".")
	if err != nil {
		return 0, 0
	}
	defer dir.Close()
	var stat unix.Statfs_t
	if unix.Fstatfs(int(dir.Fd()), &stat) != nil || stat.Bsize <= 0 {
		return 0, 0
	}
	return uint64(stat.Blocks) * uint64(stat.Bsize), uint64(stat.Bfree) * uint64(stat.Bsize)
}
