//go:build windows

package movehost

import (
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	advapi32                       = windows.NewLazySystemDLL("advapi32.dll")
	procImpersonateNamedPipeClient = advapi32.NewProc("ImpersonateNamedPipeClient")
)

// validSID 拒绝非法 SID 字符串，防止 SDDL 注入；再做系统往返校验。
func validSID(sid string) bool {
	if !validSIDFormat(sid) {
		return false
	}
	p, err := windows.UTF16PtrFromString(sid)
	if err != nil {
		return false
	}
	var parsed *windows.SID
	if err := windows.ConvertStringSidToSid(p, &parsed); err != nil {
		return false
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(parsed)))
	var str *uint16
	if err := windows.ConvertSidToStringSid(parsed, &str); err != nil {
		return false
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(str)))
	return windows.UTF16PtrToString(str) == sid
}

// tokenUserSID 从令牌取真实用户 SID（系统安全上下文，不自报）。
func tokenUserSID(tok windows.Token) (string, error) {
	var need uint32
	windows.GetTokenInformation(tok, windows.TokenUser, nil, 0, &need)
	if need == 0 {
		return "", errors.New("无法查询令牌身份")
	}
	buf := make([]byte, need)
	if err := windows.GetTokenInformation(tok, windows.TokenUser, &buf[0], need, &need); err != nil {
		return "", err
	}
	tu := (*windows.Tokenuser)(unsafe.Pointer(&buf[0]))
	var str *uint16
	if err := windows.ConvertSidToStringSid(tu.User.Sid, &str); err != nil {
		return "", err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(str)))
	return windows.UTF16PtrToString(str), nil
}

// CurrentSID 返回当前进程的真实用户 SID（当前用户模式宿主用）。
func CurrentSID() (string, error) {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok); err != nil {
		return "", err
	}
	defer windows.CloseHandle(windows.Handle(tok))
	return tokenUserSID(tok)
}

// PipeServer 是受 ACL 保护的本机命名管道服务端。
// DACL 仅向获准用户 SID 与 LocalSystem 开放；PIPE_REJECT_REMOTE_CLIENTS
// 拒绝远程客户端；同名首个实例独占（FILE_FLAG_FIRST_PIPE_INSTANCE）。
type PipeServer struct {
	name    string
	mode    uint32
	sa      windows.SecurityAttributes
	sd      *windows.SECURITY_DESCRIPTOR
	allowed map[string]bool

	mu     sync.Mutex
	h      windows.Handle // 待接入实例；0 表示需新建
	first  bool
	closed bool
	conns  map[*pipeConn]bool
}

const pipeInstances = 8

// ListenPipe 创建管道。ownerSID 为唯一获准绑定用户（首版一位）；
// 服务进程自身身份也加入 DACL（设计允许服务身份），但其调用在宿主层
// 因 SID 不等于绑定用户而被拒绝，仅作停止唤醒之用。
func ListenPipe(dataDir, ownerSID string) (*PipeServer, error) {
	if !validSID(ownerSID) {
		return nil, errors.New("获准调用者身份不合法")
	}
	ownSID, err := CurrentSID()
	if err != nil {
		return nil, fmt.Errorf("无法取得进程身份：%w", err)
	}
	// 受保护 DACL：仅绑定用户、服务进程身份与 LocalSystem；无 Everyone。
	sddl := "D:P(A;;GA;;;" + ownerSID + ")(A;;GA;;;" + ownSID + ")(A;;GA;;;SY)"
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, fmt.Errorf("无法构造管道安全描述符：%w", err)
	}
	return &PipeServer{
		name: PipeName(dataDir),
		mode: windows.PIPE_TYPE_MESSAGE | windows.PIPE_READMODE_MESSAGE | windows.PIPE_WAIT | windows.PIPE_REJECT_REMOTE_CLIENTS,
		sa: windows.SecurityAttributes{
			Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
			SecurityDescriptor: sd,
		},
		sd:      sd,
		allowed: map[string]bool{ownerSID: true, ownSID: true},
		first:   true,
		conns:   map[*pipeConn]bool{},
	}, nil
}

func (p *PipeServer) newInstance() (windows.Handle, error) {
	np, err := windows.UTF16PtrFromString(p.name)
	if err != nil {
		return 0, err
	}
	openMode := uint32(windows.PIPE_ACCESS_DUPLEX)
	if p.first {
		openMode |= windows.FILE_FLAG_FIRST_PIPE_INSTANCE
		p.first = false
	}
	return windows.CreateNamedPipe(np, openMode, p.mode, pipeInstances,
		MaxFrameBytes+4, MaxFrameBytes+4, 0, &p.sa)
}

// Accept 阻塞等待一个本机客户端，从系统安全上下文取真实 SID 并校验。
// 未获准 SID 立即断开（A08）；获准后返回连接与调用者身份。
// 实例句柄由接入循环持有：停止时 Close 以自唤醒拨号解除阻塞，
// 循环见 closed 后自行关闭句柄，避免挂起 ConnectNamedPipe 时关句柄。
func (p *PipeServer) Accept() (Conn, Caller, error) {
	p.mu.Lock()
	if p.closed {
		if p.h != 0 {
			windows.CloseHandle(p.h)
			p.h = 0
		}
		p.mu.Unlock()
		return nil, Caller{}, errors.New("管道已关闭")
	}
	if p.h == 0 {
		h, err := p.newInstance()
		if err != nil {
			p.mu.Unlock()
			return nil, Caller{}, err
		}
		p.h = h
	}
	h := p.h
	p.mu.Unlock()

	err := windows.ConnectNamedPipe(h, nil)
	if err != nil && err != windows.ERROR_PIPE_CONNECTED {
		p.mu.Lock()
		if p.closed && p.h == h {
			windows.CloseHandle(h)
			p.h = 0
		}
		p.mu.Unlock()
		return nil, Caller{}, err
	}
	// Windows 要求：服务端必须先读取一条客户端消息才能 impersonate。
	// 首帧由 Accept 预读，经 pipeConn.first 交给宿主处理。
	first, err := p.readFrame(h)
	if err != nil {
		windows.DisconnectNamedPipe(h)
		p.mu.Lock()
		if p.closed && p.h == h {
			windows.CloseHandle(h)
			p.h = 0
		}
		p.mu.Unlock()
		return nil, Caller{}, err
	}
	sid, tok, err := clientIdentity(h)
	if err != nil {
		windows.DisconnectNamedPipe(h)
		return nil, Caller{}, err
	}
	if !p.allowed[sid] {
		// 立即断开，不写应答：阻塞写会等待客户端读取，而拒绝路径
		// 不能依赖未获准客户端的行为。界面按连接失败处理。
		windows.CloseHandle(windows.Handle(tok))
		windows.DisconnectNamedPipe(h)
		return nil, Caller{}, fmt.Errorf("拒绝未获准调用者")
	}
	// 连接级令牌副本：ImpersonateNamedPipeClient 的线程令牌在连接断开后失效，
	// 复制一份供连接存续期间与后台任务使用（含 DUPLICATE 以便任务级再复制）。
	var connTok windows.Token
	err = windows.DuplicateTokenEx(tok, windows.TOKEN_QUERY|windows.TOKEN_IMPERSONATE|windows.TOKEN_DUPLICATE, nil,
		windows.SecurityImpersonation, windows.TokenImpersonation, &connTok)
	windows.CloseHandle(windows.Handle(tok))
	if err != nil {
		windows.DisconnectNamedPipe(h)
		return nil, Caller{}, err
	}
	conn := &pipeConn{h: h, tok: connTok, srv: p, first: first}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		conn.Close()
		return nil, Caller{}, errors.New("管道已关闭")
	}
	p.h = 0 // 实例已移交，下次 Accept 新建实例
	p.conns[conn] = true
	p.mu.Unlock()
	caller := Caller{
		SID:            sid,
		Impersonate:    impersonator(connTok),
		JobImpersonate: jobImpersonator(connTok),
	}
	return conn, caller, nil
}

// Close 停止接入并断开所有在途连接。自唤醒拨号解除可能挂起的
// ConnectNamedPipe；待接入实例由接入循环退出时关闭。在途连接的
// 句柄由其 Serve 协程退出时关闭（避免挂起 I/O 时跨线程关句柄）。
func (p *PipeServer) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	h := p.h
	conns := make([]*pipeConn, 0, len(p.conns))
	for c := range p.conns {
		conns = append(conns, c)
	}
	p.mu.Unlock()
	for _, c := range conns {
		c.shutdown()
	}
	if h != 0 {
		p.wake()
	}
	return nil
}

// wake 以进程自身身份拨号一次，唤醒挂起的 ConnectNamedPipe。
func (p *PipeServer) wake() {
	np, err := windows.UTF16PtrFromString(p.name)
	if err != nil {
		return
	}
	h, err := windows.CreateFile(np, windows.GENERIC_READ|windows.GENERIC_WRITE,
		0, nil, windows.OPEN_EXISTING, 0, 0)
	if err == nil {
		windows.CloseHandle(h)
	}
}

// clientIdentity impersonate 管道客户端后取其真实 SID。
func clientIdentity(pipe windows.Handle) (string, windows.Token, error) {
	r, _, callErr := procImpersonateNamedPipeClient.Call(uintptr(pipe))
	if r == 0 {
		return "", 0, fmt.Errorf("impersonate 失败：%w", callErr)
	}
	th, err := windows.GetCurrentThread()
	if err != nil {
		windows.RevertToSelf()
		return "", 0, fmt.Errorf("取线程句柄失败：%w", err)
	}
	var tok windows.Token
	err = windows.OpenThreadToken(th, windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE, true, &tok)
	windows.RevertToSelf()
	if err != nil {
		return "", 0, fmt.Errorf("打开线程令牌失败：%w", err)
	}
	sid, err := tokenUserSID(tok)
	if err != nil {
		windows.CloseHandle(windows.Handle(tok))
		return "", 0, fmt.Errorf("查询令牌 SID 失败：%w", err)
	}
	return sid, tok, nil
}

// impersonator 在锁定 OS 线程上以调用者身份执行 fn（A09：
// 服务模式不得借服务账号读取调用者无权访问的文件）。
func impersonator(tok windows.Token) func(func() error) error {
	return func(fn func() error) error {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := windows.SetThreadToken(nil, tok); err != nil {
			return err
		}
		defer windows.RevertToSelf()
		return fn()
	}
}

// jobImpersonator 为后台任务复制独立寿命的令牌；连接断开后仍有效，
// 任务结束时由 closer 释放。
func jobImpersonator(tok windows.Token) func() (func(func() error) error, func(), error) {
	return func() (func(func() error) error, func(), error) {
		var dup windows.Token
		err := windows.DuplicateTokenEx(tok, windows.TOKEN_QUERY|windows.TOKEN_IMPERSONATE, nil,
			windows.SecurityImpersonation, windows.TokenImpersonation, &dup)
		if err != nil {
			return nil, nil, err
		}
		return impersonator(dup), func() { windows.CloseHandle(windows.Handle(dup)) }, nil
	}
}

// readFrame 用重叠 I/O 读一条完整消息。等待期间周期检查关闭标志，
// 关闭时 CancelIoEx 取消挂起读，避免在挂起同步读时关闭句柄。
func (p *PipeServer) readFrame(h windows.Handle) ([]byte, error) {
	buf := make([]byte, MaxFrameBytes+4)
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(ev)
	ov := windows.Overlapped{HEvent: ev}
	var done uint32
	err = windows.ReadFile(h, buf, &done, &ov)
	if err == windows.ERROR_IO_PENDING {
		for {
			p.mu.Lock()
			closed := p.closed
			p.mu.Unlock()
			if closed {
				windows.CancelIoEx(h, &ov)
				windows.GetOverlappedResult(h, &ov, &done, true)
				return nil, errors.New("管道已关闭")
			}
			s, _ := windows.WaitForSingleObject(ev, 100)
			if s == windows.WAIT_OBJECT_0 {
				break
			}
		}
		err = windows.GetOverlappedResult(h, &ov, &done, false)
	}
	if err != nil {
		return nil, err
	}
	if done < 4 {
		return nil, errors.New("消息过短")
	}
	n := binary.BigEndian.Uint32(buf[:4])
	if n == 0 || n > MaxFrameBytes || int(n)+4 != int(done) {
		return nil, errors.New("消息长度不合法")
	}
	return buf[4:done], nil
}

func writeRawFrame(h windows.Handle, b []byte) error {
	if len(b) == 0 || len(b) > MaxFrameBytes {
		return errors.New("消息长度不合法")
	}
	frame := make([]byte, 4+len(b))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(b)))
	copy(frame[4:], b)
	var done uint32
	return windows.WriteFile(h, frame, &done, nil)
}

// pipeConn 是消息模式管道连接：一次 WriteFile/ReadFile 即一条完整帧。
// first 是 Accept 预读的首帧（impersonate 前置要求）。
// 句柄由 Serve 协程独占读写；shutdown 仅断开（解除挂起写），
// 读经 readFrame 的关闭自检取消，最终 Close 在 Serve 退出时执行。
type pipeConn struct {
	h     windows.Handle
	tok   windows.Token
	srv   *PipeServer
	first []byte
	once  sync.Once
}

func (c *pipeConn) ReadFrame() ([]byte, error) {
	if c.first != nil {
		b := c.first
		c.first = nil
		return b, nil
	}
	return c.srv.readFrame(c.h)
}

func (c *pipeConn) WriteFrame(b []byte) error {
	return writeRawFrame(c.h, b)
}

// shutdown 断开客户端连接，解除挂起的写；读由关闭自检取消。
func (c *pipeConn) shutdown() {
	windows.DisconnectNamedPipe(c.h)
}

func (c *pipeConn) Close() error {
	var err error
	c.once.Do(func() {
		windows.DisconnectNamedPipe(c.h)
		err = windows.CloseHandle(c.h)
		windows.CloseHandle(windows.Handle(c.tok))
		c.srv.mu.Lock()
		delete(c.srv.conns, c)
		c.srv.mu.Unlock()
	})
	return err
}
