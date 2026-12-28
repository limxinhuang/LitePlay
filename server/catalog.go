package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// 配置的 -media 是权限上界。库 ID 和索引路径保持不变，切回目录后可复用进度。
func validDirectory(dir string) bool {
	local, err := filepath.Localize(filepath.ToSlash(dir))
	return err == nil && local == dir && filepath.IsLocal(dir) && !privateMovePath(dir)
}

func (s *server) sharedAvailable(root *os.Root) (bool, []string) {
	list, missing := s.selected.Load().entries(root)
	return len(list) > 0 || len(missing) == 0, missing
}

func (s *server) directory(w http.ResponseWriter, path string) (*os.File, string) {
	dir, err := filepath.Localize(path)
	if err != nil || !validDirectory(dir) {
		fail(w, 400)
		return nil, ""
	}
	root, err := s.root()
	if err != nil {
		fail(w, 503)
		return nil, ""
	}
	defer root.Close()
	f, err := openMember(root, dir)
	if err != nil {
		mediaError(w, err)
		return nil, ""
	}
	st, err := f.Stat()
	if err != nil || !st.IsDir() {
		f.Close()
		fail(w, 404)
		return nil, ""
	}
	return f, dir
}

func (s *server) browse(w http.ResponseWriter, path string) {
	f, dir := s.directory(w, path)
	if f == nil {
		return
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	if err != nil {
		fail(w, 503)
		return
	}
	folders := []string{}
	for _, entry := range entries {
		if entry.IsDir() && entry.Type()&os.ModeSymlink == 0 && validDirectory(filepath.Join(dir, entry.Name())) {
			folders = append(folders, entry.Name())
		}
	}
	slices.SortFunc(folders, natural)
	reply(w, 200, map[string]any{"directory": path, "folders": folders})
}

func (s *server) selectFolder(w http.ResponseWriter, ctx context.Context, path string) {
	if s.sharedOnly && path == "." {
		fail(w, 400)
		return
	}
	f, dir := s.directory(w, path)
	if f == nil {
		return
	}
	f.Close()
	s.changeScope(w, ctx, singleScope(dir))
}

type category struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}
type scanResult struct {
	Status   string     `json:"status"`
	Count    int        `json:"count"`
	Skipped  int        `json:"skipped"`
	Bytes    int64      `json:"bytes"`
	Finished int64      `json:"finished"`
	Folders  []category `json:"folders"`
	Formats  []category `json:"formats"`
}

type catalogScan struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	result scanResult
}

func (s *server) catalogStatus() any {
	s.scan.mu.Lock()
	defer s.scan.mu.Unlock()
	scope := s.selected.Load()
	dirs := make([]string, len(scope.paths))
	for i, path := range scope.paths {
		dirs[i] = filepath.ToSlash(path)
	}
	return map[string]any{"directory": filepath.ToSlash(scope.single), "directories": dirs, "shared_only": s.sharedOnly, "whole_volume": scope.whole, "scan": s.scan.result}
}

func (job *catalogScan) stop() {
	job.mu.Lock()
	defer job.mu.Unlock()
	if job.cancel != nil {
		job.cancel()
	}
}

func (s *server) beginScan(w http.ResponseWriter) {
	if !s.startScan() {
		fail(w, 409)
		return
	}
	reply(w, 202, s.catalogStatus())
}

func (s *server) startScan() bool {
	job := &s.scan
	job.mu.Lock()
	if job.cancel != nil {
		job.mu.Unlock()
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	job.cancel = cancel
	job.result = scanResult{Status: "running"}
	scope := s.selected.Load()
	job.mu.Unlock()
	go func() {
		defer cancel()
		result := s.countVideos(ctx, scope)
		job.mu.Lock()
		defer job.mu.Unlock()
		if ctx.Err() != nil {
			result.Status = "stopped"
		}
		result.Finished = time.Now().UnixMilli()
		job.result = result
		job.cancel = nil
	}()
	return true
}

func rank(counts map[string]int) []category {
	list := make([]category, 0, len(counts))
	for name, n := range counts {
		list = append(list, category{name, n})
	}
	slices.SortFunc(list, func(a, b category) int {
		if a.Count != b.Count {
			return b.Count - a.Count
		}
		return natural(a.Name, b.Name)
	})
	return list
}

// 按需统计元数据，不读取视频内容，不向播放索引写入记录。
func (s *server) countVideos(ctx context.Context, scope *libraryScope) scanResult {
	result := scanResult{Status: "offline"}
	root, err := s.root()
	if err != nil {
		return result
	}
	defer root.Close()
	base, err := root.Stat(".")
	if err != nil {
		return result
	}
	counts, formats := map[string]int{}, map[string]int{}
	type folder struct{ path, group string }
	var pending []folder
	if scope.single != "" {
		pending = []folder{{scope.single, ""}}
	} else {
		list, missing := scope.entries(root)
		result.Skipped = len(missing)
		if len(list) == 0 && len(missing) > 0 {
			return result
		}
		for _, v := range list {
			pending = append(pending, folder{v.path, v.Name})
			counts[v.Name] = 0
		}
	}
	for len(pending) > 0 {
		if ctx.Err() != nil {
			return result
		}
		next := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		f, err := openMember(root, next.path)
		if err != nil {
			if driveError(err) || next.path == scope.single {
				return result
			}
			result.Skipped++
			continue
		}
		if scope.whole && !onMediaVolume(root, f) {
			f.Close()
			result.Skipped++
			continue
		}
		for {
			entries, readErr := f.ReadDir(128)
			for _, entry := range entries {
				if ctx.Err() != nil {
					f.Close()
					return result
				}
				p := filepath.Join(next.path, entry.Name())
				if privateMovePath(entry.Name()) || scope.whole && next.path == "." && systemFolder(entry.Name()) {
					continue
				}
				if entry.Type()&os.ModeSymlink != 0 {
					continue
				}
				if !entry.IsDir() && mediaType(p) == "" {
					continue
				}
				info, err := root.Lstat(p)
				if err != nil {
					if driveError(err) {
						f.Close()
						return result
					}
					result.Skipped++
					continue
				}
				if scope.whole && !sameDevice(base, info) {
					result.Skipped++
					continue
				}
				group := next.group
				if info.IsDir() {
					if group == "" {
						group = entry.Name()
					}
					pending = append(pending, folder{p, group})
				} else if info.Mode().IsRegular() && mediaType(p) != "" {
					counts[group]++
					formats[strings.ToUpper(strings.TrimPrefix(filepath.Ext(p), "."))]++
					result.Count++
					result.Bytes += info.Size()
				}
			}
			s.scan.mu.Lock()
			s.scan.result.Count = result.Count
			s.scan.mu.Unlock()
			if readErr != nil {
				f.Close()
				if readErr != io.EOF {
					return result
				}
				break
			}
		}
	}
	if !s.volume.accept(root) {
		return result
	}
	result.Status = "done"
	result.Folders = rank(counts)
	result.Formats = rank(formats)
	return result
}
