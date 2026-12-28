package movesink

import (
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS move_meta (
 key TEXT PRIMARY KEY NOT NULL,
 value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS move_enrollments (
 id TEXT PRIMARY KEY NOT NULL,
 digest BLOB NOT NULL,
 alias TEXT NOT NULL,
 scope TEXT NOT NULL,
 expires INTEGER NOT NULL,
 consumed INTEGER NOT NULL DEFAULT 0,
 device_id TEXT
);
CREATE TABLE IF NOT EXISTS move_devices (
 id TEXT PRIMARY KEY NOT NULL,
 alias TEXT NOT NULL,
 digest BLOB NOT NULL UNIQUE,
 generation INTEGER NOT NULL,
 scope TEXT NOT NULL,
 enrolled_at INTEGER NOT NULL,
 revoked_at INTEGER,
 last_seen INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS move_dirs (
 id TEXT PRIMARY KEY NOT NULL,
 path TEXT NOT NULL,
 identity TEXT NOT NULL,
 epoch TEXT NOT NULL,
 created INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS move_dirs_path ON move_dirs(path, epoch);
CREATE TABLE IF NOT EXISTS move_batches (
 id TEXT PRIMARY KEY NOT NULL,
 device_id TEXT NOT NULL,
 generation INTEGER NOT NULL,
 volume_id TEXT NOT NULL,
 dir_id TEXT NOT NULL,
 dir_path TEXT NOT NULL,
 dir_identity TEXT NOT NULL,
 epoch TEXT NOT NULL,
 manifest BLOB NOT NULL,
 digest TEXT NOT NULL,
 mode TEXT NOT NULL DEFAULT 'copy',
 state TEXT NOT NULL,
 revision INTEGER NOT NULL DEFAULT 1,
 reserved INTEGER NOT NULL DEFAULT 0,
 cancel_intent INTEGER NOT NULL DEFAULT 0,
 pause_user INTEGER NOT NULL DEFAULT 0,
 error TEXT NOT NULL DEFAULT '',
 created INTEGER NOT NULL,
 updated INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS move_files (
 batch_id TEXT NOT NULL,
 file_id TEXT NOT NULL,
 name TEXT NOT NULL,
 size INTEGER NOT NULL,
 sha256 TEXT NOT NULL,
 ord INTEGER NOT NULL,
 durable INTEGER NOT NULL DEFAULT 0,
 state TEXT NOT NULL DEFAULT 'pending',
 staging TEXT NOT NULL DEFAULT '',
 final_identity TEXT NOT NULL DEFAULT '',
 protect TEXT NOT NULL DEFAULT '',
 publish_intent INTEGER NOT NULL DEFAULT 0,
 error TEXT NOT NULL DEFAULT '',
 PRIMARY KEY (batch_id, file_id)
);
CREATE TABLE IF NOT EXISTS move_chunks (
 batch_id TEXT NOT NULL,
 file_id TEXT NOT NULL,
 offset INTEGER NOT NULL,
 length INTEGER NOT NULL,
 digest TEXT NOT NULL,
 PRIMARY KEY (batch_id, file_id, offset)
);
CREATE TABLE IF NOT EXISTS move_preflight (
 id TEXT PRIMARY KEY NOT NULL,
 device_id TEXT NOT NULL,
 dir_id TEXT NOT NULL,
 digest TEXT NOT NULL,
 expires INTEGER NOT NULL,
 estimate INTEGER NOT NULL,
 mode TEXT NOT NULL DEFAULT 'copy'
);
CREATE TABLE IF NOT EXISTS move_quota (
 month TEXT PRIMARY KEY NOT NULL,
 used INTEGER NOT NULL DEFAULT 0,
 reserved INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS move_receipts (
 id TEXT PRIMARY KEY NOT NULL,
 batch_id TEXT NOT NULL,
 digest TEXT NOT NULL,
 challenge TEXT NOT NULL,
 commit_version INTEGER NOT NULL,
 body BLOB NOT NULL,
 expires INTEGER NOT NULL,
 created INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS move_ops (
 id TEXT PRIMARY KEY NOT NULL,
 batch_id TEXT NOT NULL,
 kind TEXT NOT NULL,
 state TEXT NOT NULL,
 progress INTEGER NOT NULL DEFAULT 0,
 total INTEGER NOT NULL DEFAULT 0,
 error TEXT NOT NULL DEFAULT '',
 created INTEGER NOT NULL,
 updated INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS move_cleanups (
 batch_id TEXT NOT NULL,
 file_id TEXT NOT NULL,
 action_id TEXT NOT NULL,
 receipt_id TEXT NOT NULL,
 challenge TEXT NOT NULL,
 generation INTEGER NOT NULL,
 target_identity TEXT NOT NULL,
 protect_identity TEXT NOT NULL,
 target_size INTEGER NOT NULL DEFAULT 0,
 target_mtime INTEGER NOT NULL DEFAULT 0,
 protect_size INTEGER NOT NULL DEFAULT 0,
 protect_mtime INTEGER NOT NULL DEFAULT 0,
 permit_expires INTEGER NOT NULL,
 result TEXT NOT NULL DEFAULT '',
 result_time INTEGER NOT NULL DEFAULT 0,
 protect_released INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY (batch_id, file_id)
);
`

// openMoveDB 沿用播放侧的持久化策略：立即事务、忙等待、单连接、
// 回滚日志（默认 synchronous=FULL）。关键提交不依赖异步缓存。
func openMoveDB(dir string) (*sql.DB, error) {
	name := filepath.Join(dir, "move.sqlite")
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
	if _, err = db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
