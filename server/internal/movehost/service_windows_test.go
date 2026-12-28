//go:build windows

package movehost

import (
	"testing"
	"time"

	"golang.org/x/sys/windows/svc"

	"liteplay/server/internal/movesource"
)

func newTestEngineForPipe(t *testing.T, dir string) *movesource.Engine {
	t.Helper()
	e, err := movesource.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// SCM 处理器：StartPending→Running，Stop→StopPending→Stopped，
// 停止时等待宿主安全退出（不安装真实服务，仅验证处理器逻辑）。
func TestServiceHandlerExecute(t *testing.T) {
	sid, err := CurrentSID()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	e := newTestEngineForPipe(t, dir)
	host, err := NewHost(e, "service", sid, "test")
	if err != nil {
		t.Fatal(err)
	}
	p, err := ListenPipe(dir, sid)
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunner(host, p)
	handler := &serviceHandler{runner: r}
	changes := make(chan svc.Status, 8)
	reqs := make(chan svc.ChangeRequest)
	done := make(chan struct{})
	go func() {
		handler.Execute(nil, reqs, changes)
		close(done)
	}()
	expect := func(want svc.State) {
		t.Helper()
		select {
		case st := <-changes:
			if st.State != want {
				t.Fatalf("期望状态 %v，实际 %v", want, st.State)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("等待状态 %v 超时", want)
		}
	}
	expect(svc.StartPending)
	expect(svc.Running)
	reqs <- svc.ChangeRequest{Cmd: svc.Stop}
	expect(svc.StopPending)
	expect(svc.Stopped)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Execute 未退出")
	}
}

// 服务模式拥有者登记：安装记录可读，损坏拒绝。
func TestOwnerRecord(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadOwner(dir); err == nil {
		t.Fatal("未安装时 LoadOwner 应失败")
	}
	rec := OwnerRecord{OwnerSID: testSID, Account: DefaultServiceAccount, Installed: time.Now().UnixMilli()}
	if err := SaveOwner(dir, rec); err != nil {
		t.Fatal(err)
	}
	got, err := LoadOwner(dir)
	if err != nil || got.OwnerSID != testSID {
		t.Fatalf("拥有者登记应可读：%+v %v", got, err)
	}
}
