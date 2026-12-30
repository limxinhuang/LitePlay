//go:build windows

package movesource

import "liteplay/server/internal/winvault"

func protect(plain []byte) ([]byte, error)    { return winvault.Protect(plain) }
func unprotect(cipher []byte) ([]byte, error) { return winvault.Unprotect(cipher) }
