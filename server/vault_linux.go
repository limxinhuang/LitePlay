package main

import (
	"errors"
	"golang.org/x/sys/unix"
	"liteplay/server/internal/movesink"
	"net"
	"os"
	"strings"
)

func serveVault(conn net.Conn, m *moveService, req movesink.VaultRequest) error {
	c, ok := conn.(*net.UnixConn)
	if !ok {
		return errMoveFrame
	}
	if req.Path != "" && os.Getenv("LITEPLAY_MOVE_SHARE") == "media" {
		var ok bool
		req.Path, ok = strings.CutPrefix(req.Path, "Media/")
		if !ok {
			return sendMeta(c, vaultAnswer{})
		}
	}
	f, free, e := m.sink.Vault(req)
	if f != nil {
		defer f.Close()
	}
	a := vaultAnswer{Free: free, OK: e == nil, Missing: errors.Is(e, os.ErrNotExist), File: f != nil}
	if err := sendMeta(c, a); err != nil {
		return err
	}
	if f == nil {
		return nil
	}
	_, _, err := c.WriteMsgUnix([]byte{1}, unix.UnixRights(int(f.Fd())), nil)
	return err
}
func readVaultFile(conn net.Conn) (*os.File, error) {
	c, ok := conn.(*net.UnixConn)
	if !ok {
		return nil, errMoveFrame
	}
	b := make([]byte, unix.CmsgSpace(4))
	n, k, flags, _, e := c.ReadMsgUnix(make([]byte, 1), b)
	if e != nil || n != 1 || flags&unix.MSG_CTRUNC != 0 {
		return nil, errMoveFrame
	}
	msgs, e := unix.ParseSocketControlMessage(b[:k])
	if e != nil || len(msgs) != 1 {
		return nil, errMoveFrame
	}
	fds, e := unix.ParseUnixRights(&msgs[0])
	if e != nil || len(fds) != 1 {
		return nil, errMoveFrame
	}
	unix.CloseOnExec(fds[0])
	return os.NewFile(uintptr(fds[0]), "media-copy"), nil
}
