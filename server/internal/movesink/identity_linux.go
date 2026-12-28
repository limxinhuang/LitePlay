//go:build linux

package movesink

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func syncDir(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return unix.Fsync(int(f.Fd()))
}

// 在已复核的目录句柄之间发布，避免 SMB 重命名父目录后跟随同名替代物。
func (s *Sink) publishFile(b batchRow, staging, name string) error {
	from, err := s.root.Open(filepath.Dir(staging))
	if err != nil {
		return err
	}
	defer from.Close()
	to, err := s.root.Open(b.DirPath)
	if err != nil {
		return err
	}
	defer to.Close()
	info, err := to.Stat()
	if err != nil {
		return err
	}
	key, err := fileKey(to, info)
	if err != nil || deviceOf(info)+":"+key != b.DirIdent {
		return ErrDirChanged
	}
	if err = unix.Renameat2(int(from.Fd()), filepath.Base(staging), int(to.Fd()), name, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	if err = to.Sync(); err != nil {
		return err
	}
	return from.Sync()
}
