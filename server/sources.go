package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// 单目录沿用 M8 的平铺首页。多目录模式下首页只包含显式选择的入口，空列表不共享任何内容。
// 快照构造完成后不再修改，播放请求无需等待目录选择器或扫描任务。
type libraryScope struct {
	whole   bool
	single  string
	paths   []string
	members map[string]bool
}

func singleScope(path string) *libraryScope {
	return &libraryScope{single: path, paths: []string{path}}
}

func groupedScope(paths []string) (*libraryScope, error) {
	members := make(map[string]bool, len(paths))
	for _, dir := range paths {
		if dir == "." || !validDirectory(dir) || members[dir] {
			return nil, os.ErrInvalid
		}
		members[dir] = true
	}
	for _, dir := range paths {
		for p := filepath.Dir(dir); p != "."; p = filepath.Dir(p) {
			if members[p] {
				return nil, os.ErrInvalid
			}
		}
	}
	slices.SortFunc(paths, natural)
	return &libraryScope{paths: paths, members: members}, nil
}

func (scope *libraryScope) allows(path string, folder bool) bool {
	if !filepath.IsLocal(path) || privateMovePath(path) {
		return false
	}
	if scope.whole {
		name, _, _ := strings.Cut(filepath.ToSlash(path), "/")
		if systemFolder(name) {
			return false
		}
	}
	if scope.single != "" {
		return path != "." && (scope.single == "." || strings.HasPrefix(path, scope.single+string(filepath.Separator)))
	}
	if folder && scope.members[path] {
		return true
	}
	for p := filepath.Dir(path); p != "."; p = filepath.Dir(p) {
		if scope.members[p] {
			return true
		}
	}
	return false
}

func (s *server) loadScope() error {
	var dir string
	err := s.db.QueryRow("SELECT directory FROM library_scope WHERE library=?", s.library).Scan(&dir)
	if errors.Is(err, sql.ErrNoRows) {
		dir = "."
	} else if err != nil {
		return err
	}
	if dir != "" {
		if !validDirectory(dir) {
			return os.ErrInvalid
		}
		s.selected.Store(singleScope(dir))
		return nil
	}
	rows, err := s.db.Query("SELECT directory FROM library_sources WHERE library=?", s.library)
	if err != nil {
		return err
	}
	defer rows.Close()
	var paths []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return err
		}
		paths = append(paths, path)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	scope, err := groupedScope(paths)
	if err != nil {
		return err
	}
	s.selected.Store(scope)
	return nil
}

// library_scope.directory 为空时只读取 library_sources。旧版 M8 遇到空路径会拒绝启动。
func (s *server) saveScope(ctx context.Context, scope *libraryScope) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO library_scope(library,directory) VALUES(?,?)
 ON CONFLICT(library) DO UPDATE SET directory=excluded.directory`, s.library, scope.single); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM library_sources WHERE library=?", s.library); err != nil {
		return err
	}
	if scope.single == "" {
		for _, path := range scope.paths {
			if _, err = tx.ExecContext(ctx, "INSERT INTO library_sources(library,directory) VALUES(?,?)", s.library, path); err != nil {
				return err
			}
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.selected.Store(scope)
	return nil
}

func (s *server) restrictSharing() error {
	s.sharedOnly = true
	if s.selected.Load().single == "." {
		empty, _ := groupedScope(nil)
		return s.saveScope(context.Background(), empty)
	}
	return nil
}

func (s *server) changeScope(w http.ResponseWriter, ctx context.Context, scope *libraryScope) {
	s.scan.mu.Lock()
	defer s.scan.mu.Unlock()
	if s.scan.cancel != nil {
		fail(w, 409)
		return
	}
	if err := s.saveScope(ctx, scope); err != nil {
		fail(w, 500)
		return
	}
	s.scan.result = scanResult{}
	w.WriteHeader(204)
}

func (s *server) selectSources(w http.ResponseWriter, ctx context.Context, names []string) {
	if names == nil {
		fail(w, 400)
		return
	}
	paths := make([]string, len(names))
	for i, name := range names {
		dir, err := filepath.Localize(name)
		if err != nil {
			fail(w, 400)
			return
		}
		paths[i] = dir
	}
	scope, err := groupedScope(paths)
	if err != nil {
		fail(w, 400)
		return
	}
	// 只校验新加入的目录。硬盘离线时仍然可以撤销共享。
	current := s.selected.Load()
	for _, path := range scope.paths {
		if current.members[path] || current.single == path {
			continue
		}
		f, _ := s.directory(w, filepath.ToSlash(path))
		if f == nil {
			return
		}
		f.Close()
	}
	s.changeScope(w, ctx, scope)
}

func directoryInfo(root *os.Root, path string) (os.FileInfo, error) {
	f, err := openMember(root, path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, os.ErrInvalid
	}
	return info, nil
}

// 不遍历未共享的兄弟目录。部分入口掉线时其他目录仍可用。
func (scope *libraryScope) entries(root *os.Root) ([]item, []string) {
	list := []item{}
	missing := []string{}
	names := map[string]int{}
	for _, path := range scope.paths {
		names[filepath.Base(path)]++
	}
	for _, path := range scope.paths {
		info, err := directoryInfo(root, path)
		if err != nil {
			missing = append(missing, filepath.ToSlash(path))
			continue
		}
		name := filepath.Base(path)
		if names[name] > 1 {
			name = filepath.ToSlash(path)
		}
		list = append(list, item{Name: name, Kind: "folder", path: path, mtime: info.ModTime().UnixNano()})
	}
	return list, missing
}

func (scope *libraryScope) listing(root *os.Root) ([]item, error) {
	if scope.single != "" {
		return scope.readFolder(root, scope.single)
	}
	list, missing := scope.entries(root)
	if len(list) == 0 && len(missing) > 0 {
		return nil, os.ErrNotExist
	}
	return list, nil
}
