//go:build !windows && !linux && !darwin

package main

import "os"

func diskSpace(*os.Root) (uint64, uint64) { return 0, 0 }
