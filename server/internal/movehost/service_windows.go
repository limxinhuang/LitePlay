//go:build windows

package movehost

import (
	"errors"
	"fmt"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// DefaultServiceAccount 是内置低权限身份（非 LocalSystem）。
// 服务只访问自己的数据目录与管道；源文件操作一律 impersonate 调用者。
const DefaultServiceAccount = `NT AUTHORITY\LocalService`

// InstallService 显式安装服务（须由获准使用者主动执行，不自动安装、
// 不默认自启）。创建受控数据目录：服务身份与 SYSTEM 完全控制，
// 绑定用户只读（仅用于发现 host.json）。登记拥有者 SID。
// account 为空用内置 LocalService；自定义账户须已存在。
func InstallService(exePath, dataDir, ownerSID, account string, autoStart bool) error {
	if !validSID(ownerSID) {
		return errors.New("绑定用户身份不合法")
	}
	if account == "" {
		account = DefaultServiceAccount
	}
	accountSID, err := accountToSID(account)
	if err != nil {
		return fmt.Errorf("服务账户无法解析：%w", err)
	}
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("无法连接服务控制管理器（需要管理员权限）：%w", err)
	}
	defer m.Disconnect()
	if s, err := m.OpenService(ServiceName); err == nil {
		s.Close()
		return errors.New("服务已存在；请先 service-uninstall 再安装")
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return err
	}
	// 数据目录 DACL：服务身份+SYSTEM 完全控制；绑定用户只读发现。
	sddl := "D:P(A;OICI;GA;;;SY)(A;OICI;GA;;;BA)(A;OICI;GA;;;" + accountSID + ")(A;;GRGX;;;" + ownerSID + ")"
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	if err := setNamedSecurityInfo(dataDir, sd); err != nil {
		return fmt.Errorf("无法设置数据目录权限：%w", err)
	}
	rec := OwnerRecord{OwnerSID: ownerSID, Account: account, Installed: time.Now().UnixMilli()}
	if err := SaveOwner(dataDir, rec); err != nil {
		return err
	}
	startType := uint32(mgr.StartManual)
	if autoStart {
		startType = mgr.StartAutomatic
	}
	s, err := m.CreateService(ServiceName, exePath, mgr.Config{
		DisplayName:      "LitePlay 视频搬移",
		Description:      "LitePlay M20 Windows 视频搬移引擎。仅在用户显式确认后搬移并清理源文件；默认手动启动。",
		StartType:        startType,
		ErrorControl:     mgr.ErrorNormal,
		ServiceStartName: account,
		SidType:          windows.SERVICE_SID_TYPE_UNRESTRICTED,
	}, "-data", dataDir, "serve", "-service")
	if err != nil {
		return fmt.Errorf("创建服务失败：%w", err)
	}
	defer s.Close()
	return nil
}

// UninstallService 停止并删除服务。保留数据目录（绑定、任务与账本），
// 不删除任何媒体；残留数据由用户按运维文档手动处置。
func UninstallService() error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("无法连接服务控制管理器（需要管理员权限）：%w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(ServiceName)
	if err != nil {
		return errors.New("服务未安装")
	}
	defer s.Close()
	if st, err := s.Query(); err == nil && st.State != svc.Stopped {
		if _, err := s.Control(svc.Stop); err != nil {
			return fmt.Errorf("停止服务失败：%w", err)
		}
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			st, err := s.Query()
			if err != nil || st.State == svc.Stopped {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	return s.Delete()
}

// StartService / StopService / ServiceStatus 是显式运维操作。
func StartService() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(ServiceName)
	if err != nil {
		return errors.New("服务未安装")
	}
	defer s.Close()
	return s.Start()
}

func StopService() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(ServiceName)
	if err != nil {
		return errors.New("服务未安装")
	}
	defer s.Close()
	_, err = s.Control(svc.Stop)
	return err
}

func ServiceStatus() (string, error) {
	m, err := mgr.Connect()
	if err != nil {
		return "", err
	}
	defer m.Disconnect()
	s, err := m.OpenService(ServiceName)
	if err != nil {
		return "未安装", nil
	}
	defer s.Close()
	st, err := s.Query()
	if err != nil {
		return "", err
	}
	switch st.State {
	case svc.Stopped:
		return "已停止", nil
	case svc.StartPending:
		return "启动中", nil
	case svc.StopPending:
		return "停止中", nil
	case svc.Running:
		return "运行中", nil
	default:
		return fmt.Sprintf("状态 %d", st.State), nil
	}
}

// RunService 在 SCM 下运行宿主。非服务会话调用会失败。
func RunService(r *Runner) error {
	return svc.Run(ServiceName, &serviceHandler{runner: r})
}

type serviceHandler struct {
	runner *Runner
}

// Execute 实现 svc.Handler：报告状态，接受 Stop/Shutdown，
// 停止时先拒绝新请求再等待任务到达安全停点。
func (s *serviceHandler) Execute(args []string, r <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	const accepts = svc.AcceptStop | svc.AcceptShutdown
	changes <- svc.Status{State: svc.StartPending}
	s.runner.Start()
	changes <- svc.Status{State: svc.Running, Accepts: accepts}
	for c := range r {
		switch c.Cmd {
		case svc.Interrogate:
			changes <- c.CurrentStatus
		case svc.Stop, svc.Shutdown:
			changes <- svc.Status{State: svc.StopPending}
			s.runner.Stop()
			changes <- svc.Status{State: svc.Stopped}
			return false, 0
		default:
			// 不支持的控制码忽略。
		}
	}
	s.runner.Stop()
	return false, 0
}

// IsWindowsService 报告当前是否由 SCM 启动。
func IsWindowsService() bool {
	is, err := svc.IsWindowsService()
	return err == nil && is
}

func accountToSID(account string) (string, error) {
	if sidPattern.MatchString(account) {
		if validSID(account) {
			return account, nil
		}
		return "", errors.New("SID 不合法")
	}
	name, err := windows.UTF16PtrFromString(account)
	if err != nil {
		return "", err
	}
	var sid *windows.SID
	var sidLen uint32
	var domLen uint32
	var use uint32
	err = windows.LookupAccountName(nil, name, sid, &sidLen, nil, &domLen, &use)
	if err == nil {
		return "", errors.New("账户查询缓冲异常")
	}
	if sidLen == 0 {
		return "", errors.New("账户不存在")
	}
	buf := make([]byte, sidLen)
	sid = (*windows.SID)(unsafe.Pointer(&buf[0]))
	domBuf := make([]uint16, domLen+1)
	err = windows.LookupAccountName(nil, name, sid, &sidLen, &domBuf[0], &domLen, &use)
	if err != nil {
		return "", err
	}
	var str *uint16
	if err := windows.ConvertSidToStringSid(sid, &str); err != nil {
		return "", err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(str)))
	return windows.UTF16PtrToString(str), nil
}

func setNamedSecurityInfo(path string, sd *windows.SECURITY_DESCRIPTOR) error {
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil)
}

// 仅共享发现文件。令牌、任务、账本均继承服务目录的私有 ACL。
func grantDiscovery(path, sid string) error {
	current, err := CurrentSID()
	if err != nil {
		return err
	}
	if !validSID(sid) {
		return errors.New("无效发现账户")
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;" + current + ")(A;;GR;;;" + sid + ")")
	if err != nil {
		return err
	}
	return setNamedSecurityInfo(path, sd)
}
