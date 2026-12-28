package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// 单机只运行一个 8080 实例。抽象 Unix 套接字随进程退出自动释放，
// 没有文件权限保护，因此两端都必须向内核核验对端身份。
func controlAddress() string {
	return fmt.Sprintf("@liteplay-8080-%d", os.Geteuid())
}

func sameUser(c *net.UnixConn) bool {
	raw, err := c.SyscallConn()
	if err != nil {
		return false
	}
	var ok bool
	err = raw.Control(func(fd uintptr) {
		peer, err := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		ok = err == nil && peer.Uid == uint32(os.Geteuid())
	})
	return err == nil && ok
}

type controlReply struct {
	Output string
	Error  string
}

func startControl(a *access) (func(), error) {
	return listenControl(controlAddress(), a)
}

func listenControl(name string, a *access) (func(), error) {
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: name, Net: "unix"})
	if err != nil {
		return nil, errors.New("无法创建本机管理套接字")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := l.AcceptUnix()
			if err != nil {
				return
			}
			a.handleControl(c)
			c.Close()
		}
	}()
	return func() {
		l.Close()
		<-done
	}, nil
}

func (a *access) handleControl(c *net.UnixConn) {
	if !sameUser(c) {
		return
	}
	c.SetDeadline(time.Now().Add(2 * time.Second))
	var args []string
	if json.NewDecoder(io.LimitReader(c, 256)).Decode(&args) != nil {
		return
	}
	var out strings.Builder
	var reply controlReply
	if err := a.command(args, &out); err != nil {
		reply.Error = err.Error()
	} else {
		reply.Output = out.String()
	}
	c.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_ = json.NewEncoder(c).Encode(reply)
}

func runControl(args []string, out io.Writer) error {
	return sendControl(controlAddress(), args, out)
}

func sendControl(name string, args []string, out io.Writer) error {
	c, err := net.DialTimeout("unix", name, 2*time.Second)
	if err != nil {
		return errors.New("请确认服务使用 -lan 和 -control 启动，且以相同用户运行管理命令")
	}
	defer c.Close()
	if !sameUser(c.(*net.UnixConn)) {
		return errors.New("本机管理服务身份不符")
	}
	c.SetDeadline(time.Now().Add(8 * time.Second))
	var reply controlReply
	if json.NewEncoder(c).Encode(args) != nil || json.NewDecoder(c).Decode(&reply) != nil {
		return errors.New("本机管理请求失败")
	}
	if reply.Error != "" {
		return errors.New(reply.Error)
	}
	_, err = io.WriteString(out, reply.Output)
	return err
}
