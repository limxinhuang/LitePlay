//go:build !windows

package movehost

// 非 Windows 平台的服务操作占位：生产宿主只在 Windows 运行。

func InstallService(exePath, dataDir, ownerSID, account string, autoStart bool) error {
	return errWindowsOnly
}

func UninstallService() error { return errWindowsOnly }

func StartService() error { return errWindowsOnly }

func StopService() error { return errWindowsOnly }

func ServiceStatus() (string, error) { return "", errWindowsOnly }

func RunService(r *Runner) error { return errWindowsOnly }

func IsWindowsService() bool { return false }

func grantDiscovery(path, sid string) error { return errWindowsOnly }
