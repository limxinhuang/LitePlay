//go:build windows

package movehost

import (
	"os"
	"testing"

	"liteplay/server/internal/moveproto"
)

// 搬移全链路（宿主层）：预览→确认→传输→整批删除闸门→源清理。
// 真实删除原语与接收端许可已在阶段 D 独立验证；这里验证宿主队列
// 把搬移任务驱动到 done，且事件含三计数。
func TestHostMoveJob(t *testing.T) {
	h, f, src := hostFixture(t)
	p := writeVideo(t, src, "搬移样本.mp4", 120000)
	dirID := "dir-root-test0000000000000001"
	resp := call(t, h, testSID, Request{Op: "preview", DirID: dirID, Paths: []string{p}, Mode: "move"})
	if resp.Code != CodeOK || resp.Preview == nil {
		t.Fatalf("搬移预览应成功：%+v", resp)
	}
	pv := resp.Preview
	if pv.Mode != "move" || !pv.CanMove {
		t.Fatalf("预览应为搬移且目标可搬移：%+v", pv)
	}
	resp = call(t, h, testSID, Request{Op: "confirm", PreviewID: pv.PreviewID, Digest: pv.Digest, Mode: "move", Confirm: pv.Confirm})
	if resp.Code != CodeOK {
		t.Fatalf("确认应成功：%+v", resp)
	}
	batchID := resp.Task.BatchID
	waitJob(t, h, batchID, "done")
	// 源文件已按冻结清单清理。
	if _, err := os.Lstat(p); !os.IsNotExist(err) {
		t.Fatal("搬移完成后源文件应被清理")
	}
	// 事件含清理三计数。
	resp = call(t, h, testSID, Request{Op: "events", Since: 0})
	var cleanupEv *Event
	for i := range resp.Events {
		if resp.Events[i].Kind == "cleanup" && resp.Events[i].BatchID == batchID {
			cleanupEv = &resp.Events[i]
		}
	}
	if cleanupEv == nil || cleanupEv.Deleted != 1 || cleanupEv.State != "done" {
		t.Fatalf("应有清理完成事件：%+v", resp.Events)
	}
	// 清理账本权威状态。
	resp = call(t, h, testSID, Request{Op: "cleanup-status", BatchID: batchID})
	if resp.Code != CodeOK || resp.Cleanup == nil || resp.Cleanup.State != "done" || resp.Cleanup.Deleted != 1 {
		t.Fatalf("清理状态应 done：%+v", resp)
	}
	// 幂等重试：done 批次不再删除。
	resp = call(t, h, testSID, Request{Op: "cleanup-retry", BatchID: batchID})
	if resp.Code != CodeOK {
		t.Fatalf("cleanup-retry 应成功：%+v", resp)
	}
	waitJob(t, h, batchID, "done")
	f.mu.Lock()
	permits := f.permits
	f.mu.Unlock()
	if permits != 1 {
		t.Fatalf("done 批次重试不应再请求许可，permits=%d", permits)
	}
}

// D18（宿主层）：目标 CanMove=false 时搬移预览拒绝，仅复制仍可用。
func TestHostMoveDeniedReadOnly(t *testing.T) {
	h, f, src := hostFixture(t)
	f.mu.Lock()
	f.canMove = false
	f.mu.Unlock()
	p := writeVideo(t, src, "a.mp4", 4096)
	resp := call(t, h, testSID, Request{Op: "preview", DirID: "dir-root-test0000000000000001", Paths: []string{p}, Mode: "move"})
	if resp.Code != CodeEngine || resp.EngineCode != string(moveproto.Denied) {
		t.Fatalf("不可搬移目标应拒绝搬移预览：%+v", resp)
	}
	resp = call(t, h, testSID, Request{Op: "preview", DirID: "dir-root-test0000000000000001", Paths: []string{p}, Mode: "copy"})
	if resp.Code != CodeOK {
		t.Fatalf("仅复制应仍可用：%+v", resp)
	}
	if resp.Preview.CanMove {
		t.Fatal("预览应如实报告不可搬移")
	}
}
