//go:build windows

package movehost

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// dialPipe 以当前进程身份拨号管道（测试客户端）。服务端实例在
// Accept 协程中创建，拨号重试等待实例就绪。
func dialPipe(t *testing.T, name string) windows.Handle {
	t.Helper()
	np, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		h, err := windows.CreateFile(np, windows.GENERIC_READ|windows.GENERIC_WRITE,
			0, nil, windows.OPEN_EXISTING, 0, 0)
		if err == nil {
			return h
		}
		if !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || time.Now().After(deadline) {
			t.Fatalf("拨号管道失败：%v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func writeMsg(t *testing.T, h windows.Handle, b []byte) {
	t.Helper()
	frame := make([]byte, 4+len(b))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(b)))
	copy(frame[4:], b)
	var done uint32
	if err := windows.WriteFile(h, frame, &done, nil); err != nil {
		t.Fatal(err)
	}
}

func readMsg(t *testing.T, h windows.Handle) []byte {
	t.Helper()
	buf := make([]byte, MaxFrameBytes+4)
	var done uint32
	if err := windows.ReadFile(h, buf, &done, nil); err != nil {
		t.Fatal(err)
	}
	if done < 4 {
		t.Fatal("应答过短")
	}
	n := binary.BigEndian.Uint32(buf[:4])
	return buf[4 : 4+n]
}

// 管道 ACL：绑定用户（当前进程 SID）可连接并收到 hello 应答；
// 调用者 SID 来自系统安全上下文，与进程真实 SID 一致。
func TestPipeOwnerAllowed(t *testing.T) {
	sid, err := CurrentSID()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p, err := ListenPipe(dir, sid)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	type acc struct {
		conn   Conn
		caller Caller
		err    error
	}
	ch := make(chan acc, 1)
	go func() {
		c, ca, err := p.Accept()
		ch <- acc{c, ca, err}
	}()
	h := dialPipe(t, PipeName(dir))
	defer windows.CloseHandle(h)
	req, _ := json.Marshal(Request{Protocol: ProtocolVersion, RequestID: "r1", Op: "hello"})
	writeMsg(t, h, req)
	a := <-ch
	if a.err != nil {
		t.Fatalf("Accept 应成功：%v", a.err)
	}
	if a.caller.SID != sid {
		t.Fatalf("调用者 SID 应为真实进程 SID：%s != %s", a.caller.SID, sid)
	}
	// 经宿主处理 hello。连接由 Serve 退出时关闭（p.Close 触发）。
	e := newTestEngineForPipe(t, dir)
	host, err := NewHost(e, "user", sid, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	go host.Serve(a.conn, a.caller)
	raw := readMsg(t, h)
	var resp Response
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Code != CodeOK || resp.Hello == nil {
		t.Fatalf("hello 应成功：%+v", resp)
	}
}

// 未获准 SID 拒绝：DACL 允许进程身份拨号（服务唤醒通道），但
// Accept 的允许名单不含该 SID 时立即断开（A08 的第二道防线）。
// 真实第二 Windows 账户的 ACL 拒绝属隔离测试机实机项。
func TestPipeForeignDenied(t *testing.T) {
	foreign := "S-1-5-21-999-999-999-9999"
	ownSID, err := CurrentSID()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p, err := ListenPipe(dir, foreign)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	// 收紧允许名单：仅绑定用户（模拟生产服务身份不在业务允许名单）。
	p.mu.Lock()
	delete(p.allowed, ownSID)
	p.mu.Unlock()
	accErr := make(chan error, 1)
	go func() {
		c, _, err := p.Accept()
		if err == nil {
			c.Close()
		}
		accErr <- err
	}()
	h := dialPipe(t, PipeName(dir))
	defer windows.CloseHandle(h)
	// 客户端须先发首帧（impersonate 前置要求），服务端读后才能取 SID。
	req, _ := json.Marshal(Request{Protocol: ProtocolVersion, RequestID: "r1", Op: "hello"})
	writeMsg(t, h, req)
	select {
	case err := <-accErr:
		if err == nil {
			t.Fatal("未获准 SID 应被 Accept 拒绝")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("等待 Accept 拒绝超时")
	}
	// 连接已被断开，读取失败。
	buf := make([]byte, 64)
	var done uint32
	if err := windows.ReadFile(h, buf, &done, nil); err == nil {
		t.Fatal("被拒连接应已断开")
	}
}

// FILE_FLAG_FIRST_PIPE_INSTANCE：同名管道第二个服务端实例被拒。
func TestPipeFirstInstance(t *testing.T) {
	sid, err := CurrentSID()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p1, err := ListenPipe(dir, sid)
	if err != nil {
		t.Fatal(err)
	}
	defer p1.Close()
	h1, err := p1.newInstance()
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h1)
	p2, err := ListenPipe(dir, sid)
	if err != nil {
		t.Fatal(err)
	}
	defer p2.Close()
	if _, err := p2.newInstance(); err == nil {
		t.Fatal("同名管道第二个首实例应被拒绝")
	}
}

// impersonation：连接内以调用者身份执行时，线程令牌 SID 与真实 SID 一致。
func TestPipeImpersonateSID(t *testing.T) {
	sid, err := CurrentSID()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p, err := ListenPipe(dir, sid)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	type acc struct {
		conn   Conn
		caller Caller
		err    error
	}
	ch := make(chan acc, 1)
	go func() {
		c, ca, err := p.Accept()
		ch <- acc{c, ca, err}
	}()
	h := dialPipe(t, PipeName(dir))
	defer windows.CloseHandle(h)
	// 首帧触发服务端 impersonate。
	req, _ := json.Marshal(Request{Protocol: ProtocolVersion, RequestID: "r1", Op: "hello"})
	writeMsg(t, h, req)
	a := <-ch
	if a.err != nil {
		t.Fatal(a.err)
	}
	defer a.conn.Close()
	if a.caller.Impersonate == nil {
		t.Fatal("应提供 impersonation")
	}
	var innerSID string
	err = a.caller.Impersonate(func() error {
		th, err := windows.GetCurrentThread()
		if err != nil {
			return err
		}
		var tok windows.Token
		if err := windows.OpenThreadToken(th, windows.TOKEN_QUERY, false, &tok); err != nil {
			return err
		}
		defer windows.CloseHandle(windows.Handle(tok))
		s, err := tokenUserSID(tok)
		innerSID = s
		return err
	})
	if err != nil {
		t.Fatalf("impersonate 应成功：%v", err)
	}
	if innerSID != sid {
		t.Fatalf("impersonation SID 不符：%s != %s", innerSID, sid)
	}
	// 任务级 impersonation 独立寿命。
	imp, closer, err := a.caller.JobImpersonate()
	if err != nil || imp == nil || closer == nil {
		t.Fatalf("JobImpersonate 应成功：%v", err)
	}
	defer closer()
}

// Runner 停止：关闭管道后不再接受新连接，在途连接断开。
func TestRunnerStop(t *testing.T) {
	sid, err := CurrentSID()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	e := newTestEngineForPipe(t, dir)
	host, err := NewHost(e, "user", sid, "test")
	if err != nil {
		t.Fatal(err)
	}
	p, err := ListenPipe(dir, sid)
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunner(host, p)
	r.Start()
	h := dialPipe(t, PipeName(dir))
	req, _ := json.Marshal(Request{Protocol: ProtocolVersion, RequestID: "r1", Op: "hello"})
	writeMsg(t, h, req)
	var resp Response
	json.Unmarshal(readMsg(t, h), &resp)
	if resp.Code != CodeOK {
		t.Fatalf("hello 应成功：%+v", resp)
	}
	stopped := make(chan struct{})
	go func() { r.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("Runner.Stop 超时")
	}
	windows.CloseHandle(h)
	// 停止后拨号失败。
	np, _ := windows.UTF16PtrFromString(PipeName(dir))
	h2, err := windows.CreateFile(np, windows.GENERIC_READ|windows.GENERIC_WRITE,
		0, nil, windows.OPEN_EXISTING, 0, 0)
	if err == nil {
		windows.CloseHandle(h2)
		t.Fatal("停止后不应再接受连接")
	}
}

func TestStopBeforeFirstMessage(t *testing.T) {
	sid, err := CurrentSID()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p, err := ListenPipe(dir, sid)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); p.Accept() }()
	h := dialPipe(t, PipeName(dir))
	defer windows.CloseHandle(h)
	p.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("空闲连接阻塞退出")
	}
}
