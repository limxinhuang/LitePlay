//go:build !linux && !windows

package main

import "context"

func (m *hostMonitor) read(context.Context) hostStats { return hostStats{} }
