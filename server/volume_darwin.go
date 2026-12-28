package main

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

func (g *volumeGuard) accept(root *os.Root) bool {
	if !strings.HasPrefix(root.Name(), "/Volumes/") {
		return g.expected == ""
	}
	dir, err := root.Open(".")
	if err != nil {
		return false
	}
	defer dir.Close()
	var stat unix.Statfs_t
	if unix.Fstatfs(int(dir.Fd()), &stat) != nil {
		return false
	}
	mount := unix.ByteSliceToString(stat.Mntonname[:])
	device := unix.ByteSliceToString(stat.Mntfromname[:])
	key := fmt.Sprintf("%v/%s", stat.Fsid, device)
	return g.matches(mount, key, func() string { return readVolumeUUID(device) })
}
