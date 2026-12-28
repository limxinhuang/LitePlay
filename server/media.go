package main

import (
	"cmp"
	"errors"
	"liteplay/server/internal/movesink"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

func driveError(err error) bool {
	return errors.Is(err, syscall.EIO) || errors.Is(err, syscall.ENODEV) || errors.Is(err, syscall.ENXIO)
}

var formats = map[string]string{
	".mkv": "video/x-matroska", ".mp4": "video/mp4", ".m4v": "video/mp4",
	".webm": "video/webm", ".avi": "video/x-msvideo", ".mov": "video/quicktime",
	".ts": "video/mp2t", ".m2ts": "video/mp2t", ".mpg": "video/mpeg", ".mpeg": "video/mpeg",
	".wmv": "video/x-ms-wmv", ".flv": "video/x-flv",
}

func privateMovePath(path string) bool {
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if strings.EqualFold(part, movesink.StagingName) {
			return true
		}
	}
	return false
}

func mediaType(name string) string { return formats[strings.ToLower(filepath.Ext(name))] }

func digits(s string) (string, string) {
	i := 0
	for i < len(s) && '0' <= s[i] && s[i] <= '9' {
		i++
	}
	return strings.TrimLeft(s[:i], "0"), s[i:]
}

// 逐段比较数字，不把超长数字转换为整数。
func natural(a, b string) int {
	x, y := strings.ToLower(a), strings.ToLower(b)
	for x != "" && y != "" {
		if x[0] >= '0' && x[0] <= '9' && y[0] >= '0' && y[0] <= '9' {
			nx, rx := digits(x)
			ny, ry := digits(y)
			if c := cmp.Compare(len(nx), len(ny)); c != 0 {
				return c
			}
			if c := strings.Compare(nx, ny); c != 0 {
				return c
			}
			x, y = rx, ry
		} else {
			if x[0] != y[0] {
				return cmp.Compare(x[0], y[0])
			}
			x, y = x[1:], y[1:]
		}
	}
	if c := strings.Compare(x, y); c != 0 {
		return c
	}
	return strings.Compare(a, b)
}

// 即使记录已存在也从安全根重新打开，拒绝路径中后来加入的链接。
func openMember(root *os.Root, path string) (*os.File, error) {
	if !filepath.IsLocal(path) || privateMovePath(path) {
		return nil, os.ErrInvalid
	}
	for p := path; p != "."; p = filepath.Dir(p) {
		info, err := root.Lstat(p)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return nil, os.ErrInvalid
		}
	}
	return root.Open(path)
}

func inspectVideo(root *os.Root, path string) (*os.File, item, error) {
	var v item
	f, err := openMember(root, path)
	if err != nil {
		return nil, v, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, v, err
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, v, os.ErrInvalid
	}
	key, err := fileKey(f, info)
	if err != nil {
		f.Close()
		return nil, v, err
	}
	v = item{Name: filepath.Base(path), Kind: "video", Size: info.Size(), mtime: info.ModTime().UnixNano(), path: path, key: key}
	return f, v, nil
}

// 回收站可能包含已被用户删除的视频，不应出现在播放列表或继续观看中。
func systemFolder(name string) bool {
	switch strings.ToLower(name) {
	case "$recycle.bin", "system volume information", "recycler", ".trashes", ".trash", ".spotlight-v100", ".fseventsd", "lost+found":
		return true
	}
	return strings.HasPrefix(strings.ToLower(name), ".trash-")
}

func onMediaVolume(root *os.Root, f *os.File) bool {
	base, err := root.Stat(".")
	if err != nil {
		return false
	}
	info, err := f.Stat()
	return err == nil && sameDevice(base, info)
}

func (scope *libraryScope) readFolder(root *os.Root, path string) ([]item, error) {
	dir, err := openMember(root, path)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	base, err := root.Stat(".")
	if err != nil {
		return nil, err
	}
	if scope.whole && !onMediaVolume(root, dir) {
		return nil, os.ErrNotExist
	}
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	list := []item{}
	for _, entry := range entries {
		name := entry.Name()
		if privateMovePath(name) || scope.whole && path == "." && systemFolder(name) {
			continue
		}
		rel := filepath.Join(path, name)
		if entry.IsDir() {
			info, err := root.Lstat(rel)
			if driveError(err) {
				return nil, err
			}
			if err == nil && info.IsDir() && (!scope.whole || sameDevice(base, info)) {
				list = append(list, item{Kind: "folder", path: rel, Name: name, mtime: info.ModTime().UnixNano()})
			}
		} else if entry.Type().IsRegular() && mediaType(name) != "" {
			f, v, err := inspectVideo(root, rel)
			if driveError(err) {
				return nil, err
			}
			if err != nil {
				continue
			}
			if scope.whole && !onMediaVolume(root, f) {
				f.Close()
				continue
			}
			f.Close()
			list = append(list, v)
		}
	}
	slices.SortFunc(list, func(a, b item) int {
		if a.Kind != b.Kind {
			return strings.Compare(a.Kind, b.Kind)
		}
		return natural(a.Name, b.Name)
	})
	return list, nil
}
