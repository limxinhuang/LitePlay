package main

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var formats = map[string]string{
	".mkv": "video/x-matroska", ".mp4": "video/mp4", ".m4v": "video/mp4",
	".webm": "video/webm", ".avi": "video/x-msvideo", ".mov": "video/quicktime",
	".ts": "video/mp2t", ".m2ts": "video/mp2t", ".mpg": "video/mpeg", ".mpeg": "video/mpeg",
	".wmv": "video/x-ms-wmv", ".flv": "video/x-flv",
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
	if !filepath.IsLocal(path) {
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
	if err != nil || !info.Mode().IsRegular() {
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

func readFolder(root *os.Root, path string) ([]item, error) {
	dir, err := openMember(root, path)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	list := []item{}
	for _, entry := range entries {
		name := entry.Name()
		rel := filepath.Join(path, name)
		if entry.IsDir() {
			info, err := root.Lstat(rel)
			if err == nil && info.IsDir() {
				list = append(list, item{Kind: "folder", path: rel, Name: name, mtime: info.ModTime().UnixNano()})
			}
		} else if entry.Type().IsRegular() && mediaType(name) != "" {
			f, v, err := inspectVideo(root, rel)
			if err != nil {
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
