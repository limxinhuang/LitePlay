//go:build !linux

package main

import (
	"liteplay/server/internal/movesink"
	"net"
	"os"
)

func serveVault(net.Conn, *moveService, movesink.VaultRequest) error { return errMoveFrame }
func readVaultFile(net.Conn) (*os.File, error)                       { return nil, errMoveFrame }
