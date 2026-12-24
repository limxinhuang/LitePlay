//go:build unix

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func realPath(path string) (string, error) { return filepath.EvalSymlinks(path) }

func fileKey(_ *os.File, info os.FileInfo) (string, error) {
	stat := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%x", stat.Ino), nil
}
