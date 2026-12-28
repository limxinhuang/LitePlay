//go:build !linux

package main

import (
	"context"
	"errors"
	"os"
)

func readSmart(context.Context, *os.Root, string) smartReport {
	return smartReport{Status: "unsupported"}
}
func smartSnapshot(string) error { return errors.New("仅 Linux 支持 SMART 快照") }
