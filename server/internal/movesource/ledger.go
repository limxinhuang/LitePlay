package movesource

import (
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

// 清理账本是 Windows 源清理事实的唯一依据（契约 6.1）。
// 删除意图与结果都必须可靠提交；数据库损坏、磁盘满、事务失败时停止。
const ledgerSchema = `
CREATE TABLE IF NOT EXISTS cleanup_batches (
 batch_id TEXT PRIMARY KEY NOT NULL,
 mode TEXT NOT NULL,
 digest TEXT NOT NULL,
 dir_id TEXT NOT NULL,
 state TEXT NOT NULL,
 deleted INTEGER NOT NULL DEFAULT 0,
 retained INTEGER NOT NULL DEFAULT 0,
 unknown INTEGER NOT NULL DEFAULT 0,
 confirmed_at INTEGER NOT NULL DEFAULT 0,
 updated INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS cleanup_ledger (
 batch_id TEXT NOT NULL,
 file_id TEXT NOT NULL,
 name TEXT NOT NULL,
 identity TEXT NOT NULL,
 size INTEGER NOT NULL,
 sha256 TEXT NOT NULL,
 phase TEXT NOT NULL DEFAULT 'pending',
 action_id TEXT NOT NULL DEFAULT '',
 result TEXT NOT NULL DEFAULT '',
 permit_challenge TEXT NOT NULL DEFAULT '',
 permit_expires INTEGER NOT NULL DEFAULT 0,
 notified INTEGER NOT NULL DEFAULT 0,
 updated INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY (batch_id, file_id)
);
`

// 批次清理状态。
const (
	batchCleaning  = "cleaning"
	batchPreflight = "preflight"
	batchDone      = "done"
	batchPartial   = "partial"
	batchUnknown   = "unknown"
	batchKept      = "kept"
	batchCancelled = "cancelled"
)

// openLedger 打开本机清理账本。沿用接收端持久化纪律：立即事务、
// 忙等待、单连接、回滚日志（默认 synchronous=FULL）。
func (e *Engine) openLedger() (*sql.DB, error) {
	name := e.path("move-ledger.sqlite")
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		info, err := os.Lstat(name + suffix)
		if err == nil && !info.Mode().IsRegular() {
			return nil, os.ErrInvalid
		}
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	path := filepath.ToSlash(name)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(ledgerSchema); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

type ledgerBatch struct {
	BatchID     string
	Mode        string
	Digest      string
	DirID       string
	State       string
	Deleted     int
	Retained    int
	Unknown     int
	ConfirmedAt int64
}

type ledgerItem struct {
	FileID          string
	Name            string
	Identity        string
	Size            int64
	SHA256          string
	Phase           string // pending / intent / done
	ActionID        string
	Result          string // ""/deleted/failed/unknown/kept
	PermitChallenge string
	PermitExpires   int64
	Notified        bool
}

func loadLedgerBatch(db *sql.DB, batchID string) (ledgerBatch, error) {
	var b ledgerBatch
	err := db.QueryRow(`SELECT batch_id,mode,digest,dir_id,state,deleted,retained,unknown,confirmed_at
		FROM cleanup_batches WHERE batch_id=?`, batchID).
		Scan(&b.BatchID, &b.Mode, &b.Digest, &b.DirID, &b.State, &b.Deleted, &b.Retained, &b.Unknown, &b.ConfirmedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return b, os.ErrNotExist
	}
	return b, err
}

func loadLedgerItems(db *sql.DB, batchID string) ([]ledgerItem, error) {
	rows, err := db.Query(`SELECT file_id,name,identity,size,sha256,phase,action_id,result,permit_challenge,permit_expires,notified
		FROM cleanup_ledger WHERE batch_id=? ORDER BY rowid`, batchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []ledgerItem
	for rows.Next() {
		var it ledgerItem
		var notified int
		if err := rows.Scan(&it.FileID, &it.Name, &it.Identity, &it.Size, &it.SHA256, &it.Phase,
			&it.ActionID, &it.Result, &it.PermitChallenge, &it.PermitExpires, &notified); err != nil {
			return nil, err
		}
		it.Notified = notified != 0
		items = append(items, it)
	}
	return items, rows.Err()
}

// ensureLedger 在屏障通过后一次性登记批次与全部文件（单事务提交）。
// 已存在的批次不覆盖状态；文件行只补齐缺失项。
func ensureLedger(db *sql.DB, t *Task, state string, now int64) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO cleanup_batches(batch_id,mode,digest,dir_id,state,confirmed_at,updated)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT(batch_id) DO NOTHING`,
		t.BatchID, t.Mode, t.Digest, t.DirID, state, now, now); err != nil {
		return err
	}
	for _, f := range t.Files {
		if _, err := tx.Exec(`INSERT INTO cleanup_ledger(batch_id,file_id,name,identity,size,sha256,updated)
			VALUES(?,?,?,?,?,?,?) ON CONFLICT(batch_id,file_id) DO NOTHING`,
			t.BatchID, f.FileID, f.Name, f.Identity, f.Size, f.SHA256, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func setLedgerBatchState(db *sql.DB, batchID, state string, deleted, retained, unknown int, now int64) error {
	_, err := db.Exec(`UPDATE cleanup_batches SET state=?,deleted=?,retained=?,unknown=?,updated=? WHERE batch_id=?`,
		state, deleted, retained, unknown, now, batchID)
	return err
}

// writeLedgerIntent 提交删除意图：动作编号、许可挑战与有效期。
// 必须先于删除系统调用可靠落盘（契约 5.3）。
func writeLedgerIntent(db *sql.DB, batchID, fileID, actionID, challenge string, expires, now int64) error {
	_, err := db.Exec(`UPDATE cleanup_ledger SET phase='intent',action_id=?,permit_challenge=?,permit_expires=?,updated=?
		WHERE batch_id=? AND file_id=? AND result=''`,
		actionID, challenge, expires, now, batchID, fileID)
	return err
}

// writeLedgerResult 提交本地清理结果。结果一经写入不可被旧请求覆盖。
func writeLedgerResult(db *sql.DB, batchID, fileID, result string, notified bool, now int64) error {
	n := 0
	if notified {
		n = 1
	}
	_, err := db.Exec(`UPDATE cleanup_ledger SET phase='done',result=?,notified=?,updated=?
		WHERE batch_id=? AND file_id=? AND result=''`,
		result, n, now, batchID, fileID)
	return err
}

func markLedgerNotified(db *sql.DB, batchID, fileID string, now int64) error {
	_, err := db.Exec(`UPDATE cleanup_ledger SET notified=1,updated=? WHERE batch_id=? AND file_id=?`,
		now, batchID, fileID)
	return err
}
