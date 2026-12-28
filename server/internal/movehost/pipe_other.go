//go:build !windows

package movehost

import "errors"

var errWindowsOnly = errors.New("命名管道与服务模式仅支持 Windows")

// PipeServer 在非 Windows 平台为占位（开发测试用流连接代替）。
type PipeServer struct{}

func ListenPipe(dataDir, ownerSID string) (*PipeServer, error) { return nil, errWindowsOnly }

func (p *PipeServer) Accept() (Conn, Caller, error) { return nil, Caller{}, errWindowsOnly }

func (p *PipeServer) Close() error { return nil }

func CurrentSID() (string, error) { return "", errWindowsOnly }
