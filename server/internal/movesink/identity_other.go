//go:build !linux

package movesink

import "path/filepath"

func (s *Sink) publishFile(b batchRow, staging, name string) error {
	return renameNoReplace(filepath.Join(s.rootPath, filepath.FromSlash(staging)), filepath.Join(s.rootPath, filepath.FromSlash(b.DirPath), name))
}
