//go:build !windows

package movesource

import (
	"context"
	"errors"
)

// 非 Windows 平台仅供开发与回归测试：搬移清理的原语不可用，
// PrepareMove 与 RunCleanup 会明确拒绝；仅复制不受影响。
// 生产交付只面向 Windows（见 identity_windows.go）。
var errWindowsOnly = errors.New("搬移清理仅支持 Windows")

func openControlled(path string) (uintptr, error) { return 0, errWindowsOnly }

func closeControlled(h uintptr) {}

func identityOfHandle(h uintptr, path string) (sourceIdentity, error) {
	return sourceIdentity{}, errWindowsOnly
}

func parentIdentity(path string) ([16]byte, uint32, error) { return [16]byte{}, 0, errWindowsOnly }

func checkNoADS(path string) error { return errWindowsOnly }

func hashControlled(ctx context.Context, h uintptr, size int64) (string, error) {
	return "", errWindowsOnly
}

func snapshotAndHash(ctx context.Context, path string) (sourceIdentity, string, error) {
	return sourceIdentity{}, "", errWindowsOnly
}

func deleteByHandle(h uintptr) error { return errWindowsOnly }

func probePath(path string, want sourceIdentity) (string, error) { return "", errWindowsOnly }
