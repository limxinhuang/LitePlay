//go:build windows

package movesource

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

// protect 用 DPAPI（当前用户范围）保护凭据：密文只能由同一台机器的
// 同一 Windows 用户解开。禁止任何 UI 提示（CRYPTPROTECT_UI_FORBIDDEN），
// 服务与无人值守场景不得弹窗。可选熵为空：身份边界由用户账户承担。
func protect(plain []byte) ([]byte, error) {
	if len(plain) == 0 {
		return nil, errors.New("空凭据")
	}
	in := windows.DataBlob{Size: uint32(len(plain)), Data: &plain[0]}
	var out windows.DataBlob
	if err := windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}

// unprotect 解开 DPAPI 密文。失败（换用户、换机器、数据损坏）一律报错，
// 不回退到明文读取。
func unprotect(cipher []byte) ([]byte, error) {
	if len(cipher) == 0 {
		return nil, errors.New("空凭据")
	}
	in := windows.DataBlob{Size: uint32(len(cipher)), Data: &cipher[0]}
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}
