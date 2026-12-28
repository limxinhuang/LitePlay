//go:build !linux

package main

import (
	"errors"
	"io"
)

var errNoControl = errors.New("本机 ctl 命令仅支持 Linux，请在服务端终端管理设备")

func runControl([]string, io.Writer) error { return errNoControl }
func startControl(*access) (func(), error) { return nil, errNoControl }
