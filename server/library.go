package main

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

type server struct {
	trashMu    sync.Mutex
	vault      vaultCall
	versions   *renditions
	streams    atomic.Int64
	lastPlay   atomic.Int64
	volume     volumeGuard
	compat     compatibility
	db         *sql.DB
	media      string
	library    string
	selected   atomic.Pointer[libraryScope]
	sharedOnly bool
	scan       catalogScan
}

// 解析已有的父目录，避免通过链接把新建的数据目录放进媒体库。
func resolveDir(name string) (string, error) {
	path, err := filepath.Abs(name)
	if err != nil {
		return "", err
	}
	var tail string
	for {
		_, err = os.Lstat(path)
		if err == nil {
			resolved, err := realPath(path)
			if err != nil {
				return "", err
			}
			return filepath.Join(resolved, tail), nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(path)
		if parent == path {
			return filepath.Join(path, tail), nil
		}
		tail = filepath.Join(filepath.Base(path), tail)
		path = parent
	}
}

func containsDir(parent, child string) bool {
	for {
		if strings.EqualFold(parent, child) {
			return true
		}
		next := filepath.Dir(child)
		if next == child {
			return false
		}
		child = next
	}
}

func newServer(media, data string) (*server, error) {
	return newLibraryServer(media, data, "")
}

func newLibraryServer(media, data, volumeID string) (*server, error) {
	if media == "" || data == "" {
		return nil, errors.New("请同时指定 -media 和 -data")
	}
	m, me := resolveDir(media)
	d, de := resolveDir(data)
	if me != nil || de != nil || containsDir(m, d) || containsDir(d, m) {
		return nil, errors.New("请检查目录权限，媒体和数据目录不可相同或嵌套")
	}
	if info, err := os.Stat(m); err == nil && !info.IsDir() {
		return nil, errors.New("媒体路径必须是目录")
	}
	if os.MkdirAll(d, 0700) != nil {
		return nil, errors.New("无法创建数据目录")
	}
	db, err := openDB(d)
	if err != nil {
		return nil, errors.New("无法初始化 SQLite，请检查数据目录")
	}
	// 旧库以规范路径标识。新版启动器按文件系统 UUID 隔离同一挂载点的不同卷。
	key := m
	if volumeID != "" {
		key = "volume:" + strings.ToLower(volumeID)
	}
	s := &server{db: db, media: m, library: fmt.Sprintf("%x", sha256.Sum256([]byte(key)))}
	if err := s.loadScope(); err != nil {
		db.Close()
		return nil, errors.New("无法读取媒体库目录设置")
	}
	return s, nil
}

func (s *server) root() (opened *os.Root, err error) {
	defer func() {
		if err != nil && s.volume.expected != "" {
			s.volume.invalidate()
		}
	}()
	// 每次重新打开以支持整盘离线后重连，拒绝根路径被换成其他位置。
	current, err := realPath(s.media)
	if err != nil || current != s.media {
		return nil, os.ErrNotExist
	}
	root, err := os.OpenRoot(s.media)
	if err != nil {
		return nil, err
	}
	if !s.volume.accept(root) {
		root.Close()
		return nil, os.ErrNotExist
	}
	return root, nil
}
