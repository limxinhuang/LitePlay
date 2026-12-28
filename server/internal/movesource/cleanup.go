package movesource

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"time"

	"liteplay/server/internal/moveproto"
)

// 删除闸门（契约 5.2/5.3）：整批准入 → 预检落盘 → 新鲜回执 →
// 逐文件在线许可 → 写意图提交 → 最后检查 → 按句柄删除 → 关闭核实 →
// 结果提交 → 通知 Pi。任一删除失败立即停止；未知保留；成功不重复执行。

// 故障注入钩子仅供包内测试（生产为 nil）。
var (
	faultDelete      func(fileID string) error // 删除系统调用前
	faultAfterDelete func(fileID string) error // 删除标记后、关闭句柄前
	faultAfterClose  func(fileID string) error // 关闭句柄后、结果入库前
)

// errSimulatedCrash 模拟进程宕机：立即中止，不写结果，句柄交由延迟关闭
// （等价于操作系统在进程退出时关闭句柄）。
var errSimulatedCrash = errors.New("simulated crash")

// CleanupItem 是单文件清理结果（不含本机路径）。
type CleanupItem struct {
	FileID string `json:"fileId"`
	Name   string `json:"name"`
	Result string `json:"result"` // pending/deleted/failed/unknown/kept
	Detail string `json:"detail,omitempty"`
}

// CleanupReport 是批次清理报告：已清理、保留、未知三个计数。
type CleanupReport struct {
	BatchID  string        `json:"batchId"`
	State    string        `json:"state"`
	Deleted  int           `json:"deleted"`
	Retained int           `json:"retained"`
	Unknown  int           `json:"unknown"`
	Items    []CleanupItem `json:"items"`
}

// RunCleanup 执行搬移批次的源清理。仅 move 模式可用（D01）；
// 已完成批次幂等返回（D17）；已永久保留或已取消批次拒绝新删除（D15）。
// 中断后重入会先对账崩溃遗留（D14），只处理尚未完成且复核匹配的文件（D16）。
func (e *Engine) RunCleanup(ctx context.Context, t *Task, opts RunOptions) (*CleanupReport, error) {
	opts = opts.withDefaults()
	if t.Mode != "move" {
		return nil, &Error{Code: moveproto.Denied, Message: "仅复制任务不执行源清理"}
	}
	db, err := e.openLedger()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	b, err := loadLedgerBatch(db, t.BatchID)
	if err == nil {
		switch b.State {
		case batchDone:
			return reportFromLedger(db, t.BatchID)
		case batchKept:
			return nil, &Error{Code: moveproto.Denied, Message: "本批已选择永久保留，不再清理"}
		case batchCancelled:
			return nil, &Error{Code: moveproto.Denied, Message: "清理已取消，如需继续请用 cleanup-retry 显式恢复"}
		}
		if b.Digest != t.Digest || b.Mode != t.Mode || b.DirID != t.DirID {
			return nil, &Error{Code: moveproto.ManifestConflict, Message: moveproto.ManifestConflict.SafeMessage()}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	// 重发丢失的通知：只重发结果，不重复执行动作（D17）。
	if err := e.resendNotifications(db, t.BatchID); err != nil {
		return nil, err
	}
	// 失败项可重试：重置为待处理，重新走核验与许可（D13/D16）。
	// 已清理、已保留与未知项不重置。
	if _, err := db.Exec(`UPDATE cleanup_ledger SET result='',phase='pending',action_id='',permit_challenge='',permit_expires=0,notified=0,updated=?
		WHERE batch_id=? AND result='failed'`, e.now().UnixMilli(), t.BatchID); err != nil {
		return nil, err
	}
	// 在线复核：先查原任务（D06），未整批提交不得开始清理（D02/D03）。
	caps, err := e.Capabilities()
	if err != nil {
		return nil, err
	}
	if !caps.CanMove {
		return nil, &Error{Code: moveproto.Denied, Message: "目标保护不可用，当前仅支持复制"}
	}
	st, err := e.BatchStatus(t.BatchID)
	if err != nil {
		return nil, err
	}
	if st.State == moveproto.StateCancelled {
		return nil, &Error{Code: moveproto.Denied, Message: "任务已取消，禁用源清理"}
	}
	if st.State != moveproto.StateCommitted {
		return nil, &Error{Code: moveproto.Retryable, Message: "批次尚未整批提交，不能开始清理"}
	}
	// 整批屏障：对全部待清理源取得受控句柄并核验身份快照。
	// 任一项无法取得则关闭本轮句柄，不删除任何一份（D11）。
	items, err := loadLedgerItems(db, t.BatchID)
	if err != nil {
		return nil, err
	}
	itemByFile := map[string]ledgerItem{}
	for _, it := range items {
		itemByFile[it.FileID] = it
	}
	handles := map[string]uintptr{}
	defer func() {
		for _, h := range handles {
			closeControlled(h)
		}
	}()
	var pending []*SourceFile
	for i := range t.Files {
		f := &t.Files[i]
		it := itemByFile[f.FileID]
		if it.Result == moveproto.CleanupDeleted || it.Result == moveproto.CleanupKept {
			continue // 成功项不重复删除；保留项不再触碰（D16/D17）
		}
		want, err := parseIdentity(f.Identity)
		if err != nil {
			return nil, err
		}
		// 崩溃对账（D14）：已写意图但没有结果。原对象缺失或同路径
		// 已是新对象时不能取得句柄，也不能假定已安全删除：标记未知，
		// 整批停止待用户核实；绝不按同名补删（D16）。
		if it.Phase == "intent" && it.Result == "" {
			probe, err := probePath(f.Path, want)
			if err != nil {
				return nil, err
			}
			if probe != "same" {
				if err := writeLedgerResult(db, t.BatchID, f.FileID, moveproto.CleanupUnknown, false, e.now().UnixMilli()); err != nil {
					return nil, err
				}
				return e.finalizeCleanup(db, t)
			}
		}
		pending = append(pending, f)
		h, err := openControlled(f.Path)
		if err != nil {
			return nil, &Error{Code: moveproto.DeleteDenied, Message: fmt.Sprintf("%s 无法取得受控句柄，整批保留", f.Name)}
		}
		handles[f.FileID] = h
		id, err := identityOfHandle(h, f.Path)
		if err != nil || id.String() != f.Identity {
			return nil, &Error{Code: moveproto.SourceChanged, Message: fmt.Sprintf("%s 源身份与冻结快照不符，整批保留", f.Name)}
		}
		if err := checkNoADS(f.Path); err != nil {
			return nil, &Error{Code: moveproto.DeleteDenied, Message: fmt.Sprintf("%s 数据流检查失败，整批保留", f.Name)}
		}
	}
	if len(pending) == 0 {
		return e.finalizeCleanup(db, t)
	}
	// 预检完成可靠提交；数据库异常即停止（5.2.5）。
	if err := ensureLedger(db, t, batchPreflight, e.now().UnixMilli()); err != nil {
		return nil, fmt.Errorf("清理预检无法提交：%w", err)
	}
	// 先锁定并核验本机集合，再请求新鲜整批凭据（5.2.4）。
	rec, err := e.FreshReceipt(t, caps)
	if err != nil {
		return nil, err
	}
	recFiles := map[string]moveproto.ReceiptFile{}
	for _, rf := range rec.Files {
		recFiles[rf.FileID] = rf
	}
	// 经同一受控句柄完整重哈希（D09/D10：不只比较路径、长度与时间）。
	for _, f := range pending {
		want, err := parseIdentity(f.Identity)
		if err != nil {
			return nil, err
		}
		sum, err := hashControlled(ctx, handles[f.FileID], f.Size)
		if err != nil {
			return nil, err
		}
		if sum != f.SHA256 {
			return nil, &Error{Code: moveproto.HashMismatch, Message: fmt.Sprintf("%s 源内容已变化，整批保留", f.Name)}
		}
		id, err := identityOfHandle(handles[f.FileID], f.Path)
		if err != nil || id != want {
			return nil, &Error{Code: moveproto.SourceChanged, Message: fmt.Sprintf("%s 源身份变化，整批保留", f.Name)}
		}
	}
	if err := setLedgerBatchState(db, t.BatchID, batchCleaning, 0, 0, 0, e.now().UnixMilli()); err != nil {
		return nil, err
	}
	// 逐文件：许可 → 意图提交 → 最后检查 → 删除 → 关闭核实 → 结果提交 → 通知。
	for _, f := range pending {
		if err := ctx.Err(); err != nil {
			break // 停点为单文件边界
		}
		lb, err := loadLedgerBatch(db, t.BatchID)
		if err != nil {
			return nil, err
		}
		if lb.State == batchCancelled || lb.State == batchKept {
			break
		}
		st, err := e.BatchStatus(t.BatchID)
		if err != nil {
			return nil, err
		}
		if st.State != moveproto.StateCommitted {
			break // 取消、失败或撤销：后续文件不再清理（D08/D15）
		}
		h := handles[f.FileID]
		want, err := parseIdentity(f.Identity)
		if err != nil {
			return nil, err
		}
		// 操作前重新检查局部身份（5.2.6）。崩溃遗留已在屏障处对账。
		id, err := identityOfHandle(h, f.Path)
		if err != nil || id != want {
			if err := writeLedgerResult(db, t.BatchID, f.FileID, moveproto.CleanupUnknown, false, e.now().UnixMilli()); err != nil {
				return nil, err
			}
			break
		}
		// 在线许可：绑定本次挑战与当前目标身份。
		challenge := randomChallenge()
		expected := recFiles[f.FileID].FinalIdentity
		permit, err := e.waitPermit(ctx, t.BatchID, rec.ReceiptID, f.FileID, challenge, expected, opts.PollEvery)
		if err != nil {
			if err := writeLedgerResult(db, t.BatchID, f.FileID, moveproto.CleanupFailed, false, e.now().UnixMilli()); err != nil {
				return nil, err
			}
			break
		}
		if permit.ActionID == "" || permit.Challenge != challenge || permit.TargetIdentity != expected ||
			permit.Expires <= e.now().UnixMilli() {
			if err := writeLedgerResult(db, t.BatchID, f.FileID, moveproto.CleanupFailed, false, e.now().UnixMilli()); err != nil {
				return nil, err
			}
			break
		}
		// 写删除意图并提交（先于删除系统调用）。
		if err := writeLedgerIntent(db, t.BatchID, f.FileID, permit.ActionID, challenge, permit.Expires, e.now().UnixMilli()); err != nil {
			return nil, fmt.Errorf("删除意图无法提交：%w", err)
		}
		// 最后检查：取消状态、局部身份、许可有效期。
		lb, err = loadLedgerBatch(db, t.BatchID)
		if err != nil {
			return nil, err
		}
		if lb.State == batchCancelled || lb.State == batchKept || ctx.Err() != nil {
			break
		}
		id, err = identityOfHandle(h, f.Path)
		if err != nil || id != want || permit.Expires <= e.now().UnixMilli() {
			if err := writeLedgerResult(db, t.BatchID, f.FileID, moveproto.CleanupUnknown, false, e.now().UnixMilli()); err != nil {
				return nil, err
			}
			break
		}
		// 按句柄删除。
		if faultDelete != nil {
			if err := faultDelete(f.FileID); err != nil {
				if errors.Is(err, errSimulatedCrash) {
					return nil, errSimulatedCrash
				}
				if err := writeLedgerResult(db, t.BatchID, f.FileID, moveproto.CleanupFailed, false, e.now().UnixMilli()); err != nil {
					return nil, err
				}
				break
			}
		}
		if err := deleteByHandle(h); err != nil {
			if err := writeLedgerResult(db, t.BatchID, f.FileID, moveproto.CleanupFailed, false, e.now().UnixMilli()); err != nil {
				return nil, err
			}
			break // 任何删除失败均停止后续删除（D13）
		}
		if faultAfterDelete != nil {
			if err := faultAfterDelete(f.FileID); err != nil {
				return nil, errSimulatedCrash
			}
		}
		closeControlled(h)
		delete(handles, f.FileID)
		if faultAfterClose != nil {
			if err := faultAfterClose(f.FileID); err != nil {
				return nil, errSimulatedCrash
			}
		}
		// 核实原对象状态：删除标记＋最后句柄关闭已完成，
		// 路径无对象或已是新对象均说明原对象已清理；原对象仍在则失败。
		result := moveproto.CleanupUnknown
		if probe, err := probePath(f.Path, want); err == nil {
			switch probe {
			case "gone", "different":
				result = moveproto.CleanupDeleted
			case "same":
				result = moveproto.CleanupFailed
			}
		}
		// 写本地结果并提交（Windows 账本是源清理事实依据）。
		if err := writeLedgerResult(db, t.BatchID, f.FileID, result, false, e.now().UnixMilli()); err != nil {
			return nil, fmt.Errorf("清理结果无法提交：%w", err)
		}
		// 通知 Pi 对账；通知丢失时结果已在本地，重入重发即可。
		if _, err := e.CleanupResult(t.BatchID, f.FileID, permit.ActionID, result); err != nil {
			break
		}
		if err := markLedgerNotified(db, t.BatchID, f.FileID, e.now().UnixMilli()); err != nil {
			return nil, err
		}
		if result != moveproto.CleanupDeleted {
			break
		}
	}
	return e.finalizeCleanup(db, t)
}

// waitPermit 轮询单文件在线许可。核验由接收端后台完整重核验，
// 短请求启动、状态轮询取许可；不沿用过期许可。
func (e *Engine) waitPermit(ctx context.Context, batchID, receiptID, fileID, challenge, expected string, poll time.Duration) (*moveproto.CleanupPermit, error) {
	for {
		res, err := e.CleanupCheck(batchID, receiptID, fileID, challenge, expected)
		if err != nil {
			return nil, err
		}
		if res.State == moveproto.CleanupReady && res.Permit != nil {
			return res.Permit, nil
		}
		if res.State != moveproto.CleanupVerifying {
			return nil, &Error{Code: moveproto.CleanupUncertain, Message: moveproto.CleanupUncertain.SafeMessage()}
		}
		if err := sleepCtx(ctx, poll); err != nil {
			return nil, err
		}
	}
}

func randomChallenge() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// resendNotifications 重发已提交但未送达的清理结果（D17）。
func (e *Engine) resendNotifications(db *sql.DB, batchID string) error {
	items, err := loadLedgerItems(db, batchID)
	if err != nil {
		return err
	}
	for _, it := range items {
		if it.Result != "" && !it.Notified && it.ActionID != "" {
			if _, err := e.CleanupResult(batchID, it.FileID, it.ActionID, it.Result); err != nil {
				return err
			}
			if err := markLedgerNotified(db, batchID, it.FileID, e.now().UnixMilli()); err != nil {
				return err
			}
		}
	}
	return nil
}

func loadLedgerItem(db *sql.DB, batchID, fileID string) (ledgerItem, error) {
	items, err := loadLedgerItems(db, batchID)
	if err != nil {
		return ledgerItem{}, err
	}
	for _, it := range items {
		if it.FileID == fileID {
			return it, nil
		}
	}
	return ledgerItem{}, os.ErrNotExist
}

// finalizeCleanup 统计三个计数并落盘批次状态。
func (e *Engine) finalizeCleanup(db *sql.DB, t *Task) (*CleanupReport, error) {
	items, err := loadLedgerItems(db, t.BatchID)
	if err != nil {
		return nil, err
	}
	var deleted, retained, unknown, pending int
	for _, it := range items {
		switch it.Result {
		case moveproto.CleanupDeleted:
			deleted++
		case moveproto.CleanupFailed, moveproto.CleanupKept:
			retained++
		case moveproto.CleanupUnknown:
			unknown++
		default:
			pending++
		}
	}
	retained += pending // 待处理项同样是保留状态
	b, err := loadLedgerBatch(db, t.BatchID)
	if err != nil {
		return nil, err
	}
	state := batchPartial
	switch {
	case b.State == batchCancelled:
		state = batchCancelled
	case deleted == len(t.Files):
		state = batchDone
	case unknown > 0:
		state = batchUnknown
	}
	if err := setLedgerBatchState(db, t.BatchID, state, deleted, retained, unknown, e.now().UnixMilli()); err != nil {
		return nil, err
	}
	return reportFromLedger(db, t.BatchID)
}

func reportFromLedger(db *sql.DB, batchID string) (*CleanupReport, error) {
	b, err := loadLedgerBatch(db, batchID)
	if err != nil {
		return nil, err
	}
	items, err := loadLedgerItems(db, batchID)
	if err != nil {
		return nil, err
	}
	rep := &CleanupReport{BatchID: batchID, State: b.State, Deleted: b.Deleted, Retained: b.Retained, Unknown: b.Unknown}
	for _, it := range items {
		ci := CleanupItem{FileID: it.FileID, Name: it.Name, Result: it.Result}
		if ci.Result == "" {
			ci.Result = "pending"
		}
		switch it.Result {
		case moveproto.CleanupUnknown:
			ci.Detail = "原件缺失或被替换，清理结果待核实"
		case moveproto.CleanupFailed:
			ci.Detail = "清理失败，源文件保留"
		case moveproto.CleanupKept:
			ci.Detail = "用户选择永久保留"
		}
		rep.Items = append(rep.Items, ci)
	}
	return rep, nil
}

// CleanupStatus 查询本机清理账本（源清理事实依据）。
func (e *Engine) CleanupStatus(batchID string) (*CleanupReport, error) {
	db, err := e.openLedger()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rep, err := reportFromLedger(db, batchID)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("无此批次的清理记录")
	}
	return rep, err
}

// RetryCleanup 显式恢复：允许从部分清理、未知或已取消状态继续。
// 已永久保留与已完成批次不可重试。
func (e *Engine) RetryCleanup(ctx context.Context, t *Task, opts RunOptions) (*CleanupReport, error) {
	db, err := e.openLedger()
	if err != nil {
		return nil, err
	}
	b, err := loadLedgerBatch(db, t.BatchID)
	if err != nil {
		db.Close()
		return nil, err
	}
	if b.State == batchCancelled {
		err = setLedgerBatchState(db, t.BatchID, batchPartial, b.Deleted, b.Retained, b.Unknown, e.now().UnixMilli())
	}
	db.Close()
	if err != nil {
		return nil, err
	}
	return e.RunCleanup(ctx, t, opts)
}

// CancelCleanup 用户取消清理：不再启动新的删除，保留待处理对象（D15）。
// 清理尚未启动时也允许取消（登记取消意图，跨重启保留）。
func (e *Engine) CancelCleanup(batchID string) error {
	db, err := e.openLedger()
	if err != nil {
		return err
	}
	defer db.Close()
	b, err := loadLedgerBatch(db, batchID)
	if errors.Is(err, os.ErrNotExist) {
		t, terr := e.LoadTask(batchID)
		if terr != nil {
			return terr
		}
		if t.Mode != "move" {
			return &Error{Code: moveproto.Denied, Message: "仅复制任务无清理可取消"}
		}
		return ensureLedger(db, t, batchCancelled, e.now().UnixMilli())
	}
	if err != nil {
		return err
	}
	if b.State == batchDone || b.State == batchKept {
		return &Error{Code: moveproto.Denied, Message: "批次已终结，无需取消"}
	}
	return setLedgerBatchState(db, batchID, batchCancelled, b.Deleted, b.Retained, b.Unknown, e.now().UnixMilli())
}

// KeepCleanup 用户选择永久保留剩余源文件：待处理与失败项标记保留，
// 不再启动任何删除。已清理项不受影响。
func (e *Engine) KeepCleanup(batchID string) (*CleanupReport, error) {
	db, err := e.openLedger()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	b, err := loadLedgerBatch(db, batchID)
	if err != nil {
		return nil, err
	}
	if b.State == batchDone {
		return reportFromLedger(db, batchID)
	}
	now := e.now().UnixMilli()
	if _, err := db.Exec(`UPDATE cleanup_ledger SET result='kept',phase='done',updated=? WHERE batch_id=? AND result=''`,
		now, batchID); err != nil {
		return nil, err
	}
	var deleted, retained, unknown int
	if err := db.QueryRow(`SELECT
		SUM(CASE WHEN result='deleted' THEN 1 ELSE 0 END),
		SUM(CASE WHEN result IN ('failed','kept') THEN 1 ELSE 0 END),
		SUM(CASE WHEN result='unknown' THEN 1 ELSE 0 END)
		FROM cleanup_ledger WHERE batch_id=?`, batchID).Scan(&deleted, &retained, &unknown); err != nil {
		return nil, err
	}
	state := batchKept
	if unknown > 0 {
		state = batchUnknown
	}
	if err := setLedgerBatchState(db, batchID, state, deleted, retained, unknown, now); err != nil {
		return nil, err
	}
	return reportFromLedger(db, batchID)
}

// ConfirmCleanup 用户对未知项核实后确认对账：仅 unknown 可确认，
// 结果只能是 deleted（已核实原件确实清理）或 kept（原件保留）。
// 绝不自动删除同名对象。
func (e *Engine) ConfirmCleanup(batchID, fileID, result string) (*CleanupReport, error) {
	if result != moveproto.CleanupDeleted && result != moveproto.CleanupKept {
		return nil, &Error{Code: moveproto.Invalid, Message: "确认结果只能是 deleted 或 kept"}
	}
	db, err := e.openLedger()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	it, err := loadLedgerItem(db, batchID, fileID)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("无此文件的清理记录")
	}
	if err != nil {
		return nil, err
	}
	if it.Result != moveproto.CleanupUnknown {
		return nil, &Error{Code: moveproto.Denied, Message: "仅未知项需要用户确认"}
	}
	now := e.now().UnixMilli()
	if _, err := db.Exec(`UPDATE cleanup_ledger SET result=?,updated=? WHERE batch_id=? AND file_id=? AND result='unknown'`,
		result, now, batchID, fileID); err != nil {
		return nil, err
	}
	// 确认 deleted 时向 Pi 补报对账（动作编号沿用原许可）。
	if result == moveproto.CleanupDeleted && it.ActionID != "" {
		if _, err := e.CleanupResult(batchID, fileID, it.ActionID, moveproto.CleanupDeleted); err == nil {
			_ = markLedgerNotified(db, batchID, fileID, now)
		}
	}
	var deleted, retained, unknown int
	if err := db.QueryRow(`SELECT
		SUM(CASE WHEN result='deleted' THEN 1 ELSE 0 END),
		SUM(CASE WHEN result IN ('failed','kept') THEN 1 ELSE 0 END),
		SUM(CASE WHEN result='unknown' THEN 1 ELSE 0 END)
		FROM cleanup_ledger WHERE batch_id=?`, batchID).Scan(&deleted, &retained, &unknown); err != nil {
		return nil, err
	}
	b, err := loadLedgerBatch(db, batchID)
	if err != nil {
		return nil, err
	}
	total := deleted + retained + unknown
	state := batchPartial
	switch {
	case deleted == total:
		state = batchDone
	case unknown > 0:
		state = batchUnknown
	case b.State == batchKept:
		state = batchKept
	}
	if err := setLedgerBatchState(db, batchID, state, deleted, retained, unknown, now); err != nil {
		return nil, err
	}
	return reportFromLedger(db, batchID)
}
