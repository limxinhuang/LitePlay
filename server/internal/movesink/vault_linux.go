package movesink

import (
	"fmt"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var vaultToken = regexp.MustCompile("^[0-9a-f]{32}$")

func vaultOpen(dir int, name string, flags int, mode uint64) (int, error) {
	return unix.Openat2(dir, name, &unix.OpenHow{Flags: uint64(flags | unix.O_CLOEXEC | unix.O_NOFOLLOW), Mode: mode,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_XDEV | unix.RESOLVE_NO_SYMLINKS})
}
func vaultStat(dir int, name string) (unix.Stat_t, error) {
	var st unix.Stat_t
	if e := unix.Fstatat(dir, name, &st, unix.AT_SYMLINK_NOFOLLOW); e != nil {
		return st, e
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		return st, os.ErrInvalid
	}
	return st, nil
}
func matchVault(dir int, name string, q VaultRequest) bool {
	st, e := vaultStat(dir, name)
	return e == nil && fmt.Sprintf("%x", st.Ino) == q.Key && st.Size == q.Size && st.Mtim.Nano() == q.Mtime
}

// Vault holds only generated files and explicitly recycled original videos.
// The player receives individual descriptors, never a writable directory.
func (s *Sink) Vault(q VaultRequest) (*os.File, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.writable || s.mountProbe == nil || !s.mountProbe() || !s.ownsStaging() {
		return nil, 0, os.ErrPermission
	}
	dir, e := s.root.Open(".")
	if e != nil {
		return nil, 0, e
	}
	defer dir.Close()
	root := int(dir.Fd())
	stage, e := vaultOpen(root, StagingName, unix.O_DIRECTORY|unix.O_RDONLY, 0)
	if e != nil {
		return nil, 0, e
	}
	defer unix.Close(stage)
	var fs unix.Statfs_t
	if e = unix.Fstatfs(stage, &fs); e != nil {
		return nil, 0, e
	}
	free := int64(fs.Bavail) * int64(fs.Bsize)
	if q.Op == "space" {
		return nil, free, nil
	}
	if !vaultToken.MatchString(q.Token) {
		return nil, 0, os.ErrInvalid
	}
	name := "copy-" + q.Token + ".mp4"
	switch q.Op {
	case "create", "open":
		flags := unix.O_RDONLY | unix.O_NONBLOCK
		mode := uint64(0)
		if q.Op == "create" {
			flags = unix.O_RDWR | unix.O_CREAT | unix.O_EXCL
			mode = 0600
		}
		fd, err := vaultOpen(stage, name, flags, mode)
		if err != nil {
			return nil, 0, err
		}
		var info unix.Stat_t
		if unix.Fstat(fd, &info) != nil || info.Mode&unix.S_IFMT != unix.S_IFREG || info.Nlink != 1 {
			unix.Close(fd)
			return nil, 0, os.ErrInvalid
		}
		if q.Op == "create" {
			_ = unix.Fsync(stage)
		}
		return os.NewFile(uintptr(fd), "liteplay-copy"), free, nil
	case "remove":
		if _, e = vaultStat(stage, name); e != nil {
			return nil, 0, e
		}
		return nil, free, unix.Unlinkat(stage, name, 0)
	case "trash", "restore", "purge":
	default:
		return nil, 0, os.ErrInvalid
	}
	// No links, nested mounts, protected directories or arbitrary overwrite.
	path := q.Path
	if !filepath.IsLocal(path) || filepath.Clean(path) != path || path == "." ||
		(s.scopePath != "" && s.scopePath != "." && !strings.HasPrefix(path, s.scopePath+"/")) {
		return nil, 0, os.ErrPermission
	}
	for _, part := range strings.Split(path, "/") {
		if strings.EqualFold(part, StagingName) || systemFolder(part) {
			return nil, 0, os.ErrPermission
		}
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".mkv", ".m4v", ".mov", ".avi", ".webm", ".ts", ".m2ts", ".mpg", ".mpeg", ".wmv", ".flv":
	default:
		return nil, 0, os.ErrPermission
	}
	hidden := "trash-" + q.Token + ".bin"
	if q.Op == "purge" {
		if !matchVault(stage, hidden, q) {
			return nil, 0, os.ErrInvalid
		}
		if e = unix.Unlinkat(stage, hidden, 0); e == nil {
			_ = unix.Fsync(stage)
		}
		return nil, free, e
	}
	parent, e := vaultOpen(root, filepath.Dir(path), unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if e != nil {
		return nil, 0, e
	}
	defer unix.Close(parent)
	from, to, src, dst := parent, stage, filepath.Base(path), hidden
	if q.Op == "restore" {
		from, to, src, dst = to, from, dst, src
	}
	if !matchVault(from, src, q) {
		return nil, 0, os.ErrInvalid
	}
	if e = unix.Renameat2(from, src, to, dst, unix.RENAME_NOREPLACE); e != nil {
		return nil, 0, e
	}
	if !matchVault(to, dst, q) {
		_ = unix.Renameat2(to, dst, from, src, unix.RENAME_NOREPLACE)
		return nil, 0, os.ErrInvalid
	}
	_ = unix.Fsync(to)
	_ = unix.Fsync(from)
	return nil, free, nil
}
