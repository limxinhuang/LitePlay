//go:build !darwin && !linux

package main

import "os"

func (g *volumeGuard) accept(_ *os.Root) bool { return g.expected == "" }
