//go:build !windows

package movesource

import "errors"

// 非 Windows 平台仅供开发与回归测试：凭据按原样保存，没有系统级保护。
// 生产交付只面向 Windows（DPAPI，见 protect_windows.go）；CLI 在这些
// 平台启动时会打印明确警告。测试只使用临时目录与合成凭据。
func protect(plain []byte) ([]byte, error) {
	if len(plain) == 0 {
		return nil, errors.New("空凭据")
	}
	return append([]byte(nil), plain...), nil
}

func unprotect(cipher []byte) ([]byte, error) {
	if len(cipher) == 0 {
		return nil, errors.New("空凭据")
	}
	return append([]byte(nil), cipher...), nil
}
