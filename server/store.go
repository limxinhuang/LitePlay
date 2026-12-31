package main

import (
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS library_scope (
 library TEXT PRIMARY KEY NOT NULL,
 directory TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS library_sources (
 library TEXT NOT NULL REFERENCES library_scope(library) ON DELETE CASCADE,
 directory TEXT NOT NULL,
 PRIMARY KEY(library, directory)
);
CREATE TABLE IF NOT EXISTS media (
 id TEXT PRIMARY KEY NOT NULL DEFAULT (lower(hex(randomblob(16)))),
 library TEXT NOT NULL,
 path TEXT NOT NULL,
 kind TEXT NOT NULL CHECK(kind IN ('folder','video')),
 size_bytes INTEGER NOT NULL,
 mtime_ns INTEGER NOT NULL,
 file_key TEXT NOT NULL,
 UNIQUE(library,path)
);
CREATE TABLE IF NOT EXISTS progress (
 media_id TEXT PRIMARY KEY NOT NULL REFERENCES media(id) ON DELETE CASCADE,
 position_ms INTEGER NOT NULL CHECK(position_ms BETWEEN 0 AND duration_ms),
 duration_ms INTEGER NOT NULL CHECK(duration_ms>0),
 revision INTEGER NOT NULL CHECK(revision>0),
 updated_at INTEGER NOT NULL,
 completed INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS progress_recent ON progress(updated_at DESC);
CREATE TABLE IF NOT EXISTS hls_index (
 media_id TEXT PRIMARY KEY NOT NULL REFERENCES media(id) ON DELETE CASCADE,
 video_track INTEGER NOT NULL,
 start_sec REAL NOT NULL,
 duration_ms INTEGER NOT NULL,
 cuts BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS devices (
 id INTEGER PRIMARY KEY,
 library TEXT NOT NULL,
 name TEXT NOT NULL,
 digest BLOB NOT NULL UNIQUE,
 created_at INTEGER NOT NULL,
 revoked_at INTEGER
);
CREATE TABLE IF NOT EXISTS trash_grants (
 device INTEGER NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
 volume TEXT NOT NULL, PRIMARY KEY(device,volume)
);
CREATE TABLE IF NOT EXISTS recycle (
 token TEXT PRIMARY KEY, volume TEXT NOT NULL, video TEXT NOT NULL, path TEXT NOT NULL,
 size INTEGER NOT NULL, stamp INTEGER NOT NULL, filekey TEXT NOT NULL, expires INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS recycle_volume ON recycle(volume,expires);
`

func openDB(dir string) (*sql.DB, error) {
	name := filepath.Join(dir, "liteplay.sqlite")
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

type item struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Size      int64  `json:"size_bytes"`
	path, key string
	mtime     int64
}

// 一批目录项一次提交。仅对确认已被替换的文件注销旧 ID 和进度。
func (s *server) index(items []item) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i := range items {
		v := &items[i]
		_, err = tx.Exec(`DELETE FROM media WHERE library=? AND path=? AND
    (kind<>? OR (kind='video' AND (size_bytes<>? OR mtime_ns<>? OR file_key<>?)))`,
			s.library, v.path, v.Kind, v.Size, v.mtime, v.key)
		if err != nil {
			return err
		}
		err = tx.QueryRow(`INSERT INTO media(library,path,kind,size_bytes,mtime_ns,file_key)
    VALUES(?,?,?,?,?,?) ON CONFLICT(library,path) DO UPDATE SET mtime_ns=excluded.mtime_ns
    RETURNING id`, s.library, v.path, v.Kind, v.Size, v.mtime, v.key).Scan(&v.ID)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *server) lookup(id, kind string) (item, error) {
	v := item{ID: id, Kind: kind}
	err := s.db.QueryRow(`SELECT path,size_bytes,mtime_ns,file_key FROM media WHERE library=? AND id=? AND kind=?`, s.library, id, kind).Scan(&v.path, &v.Size, &v.mtime, &v.key)
	if err == nil && !s.selected.Load().allows(v.path, kind == "folder") {
		return item{}, sql.ErrNoRows
	}
	v.Name = filepath.Base(v.path)
	return v, err
}

type progress struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	Position  int64  `json:"position_ms"`
	Duration  int64  `json:"duration_ms"`
	Revision  int64  `json:"revision"`
	Updated   int64  `json:"updated_at"`
	Completed bool   `json:"completed"`
}

type update struct {
	Position *int64 `json:"position_ms"`
	Duration *int64 `json:"duration_ms"`
	Expected *int64 `json:"expected_revision"`
}

func (u update) valid() bool {
	return u.Position != nil && u.Duration != nil && u.Expected != nil &&
		*u.Duration > 0 && *u.Position >= 0 && *u.Position <= *u.Duration && *u.Expected >= 0
}

var errConflict = errors.New("revision_conflict")

// BEGIN IMMEDIATE 在检查版本前获取写锁，旧会话不能覆盖新记录。
func (s *server) playback(id string, u *update) (progress, error) {
	p := progress{ID: id}
	tx, err := s.db.Begin()
	if err != nil {
		return p, err
	}
	defer tx.Rollback()
	var path string
	err = tx.QueryRow(`SELECT m.path,coalesce(position_ms,0),coalesce(duration_ms,0),coalesce(revision,0),
   coalesce(updated_at,0),coalesce(completed,0) FROM media m LEFT JOIN progress ON media_id=m.id
   WHERE m.id=? AND m.library=? AND m.kind='video'`, id, s.library).Scan(&path, &p.Position, &p.Duration, &p.Revision, &p.Updated, &p.Completed)
	if err == nil && !s.selected.Load().allows(path, false) {
		return p, sql.ErrNoRows
	}
	if err != nil || u == nil {
		return p, err
	}
	if p.Revision != *u.Expected {
		return p, errConflict
	}
	p.Revision++
	p.Position, p.Duration = *u.Position, *u.Duration
	p.Completed = p.Position >= p.Duration-p.Duration/20
	// 同一毫秒的多次写入也保持确定的顺序。
	err = tx.QueryRow(`INSERT INTO progress(media_id,position_ms,duration_ms,revision,completed,updated_at)
   VALUES(?,?,?,?,?,max(?,coalesce((SELECT max(updated_at)+1 FROM progress),0)))
   ON CONFLICT(media_id) DO UPDATE SET position_ms=excluded.position_ms,duration_ms=excluded.duration_ms,
   revision=excluded.revision,completed=excluded.completed,updated_at=excluded.updated_at RETURNING updated_at`,
		id, p.Position, p.Duration, p.Revision, p.Completed, time.Now().UnixMilli()).Scan(&p.Updated)
	if err != nil {
		return p, err
	}
	return p, tx.Commit()
}

func (s *server) recent() ([]progress, error) {
	rows, err := s.db.Query(`SELECT id,path,position_ms,duration_ms,revision,updated_at
   FROM progress JOIN media ON media_id=id WHERE library=? AND position_ms>0 AND completed=0
   AND NOT EXISTS(SELECT 1 FROM recycle WHERE volume=? AND video=media.id)
   ORDER BY updated_at DESC`, s.library, s.trashVolume())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []progress{}
	scope := s.selected.Load()
	for rows.Next() {
		var p progress
		if err := rows.Scan(&p.ID, &p.Name, &p.Position, &p.Duration, &p.Revision, &p.Updated); err != nil {
			return nil, err
		}
		if !scope.allows(p.Name, false) {
			continue
		}
		p.Name = filepath.Base(p.Name)
		list = append(list, p)
	}
	return list, rows.Err()
}
