//go:build unix

package main

import (
	"os"
	"testing"
)

func sparse(t *testing.T, f *os.File) {}
