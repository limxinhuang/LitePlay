package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"syscall"
	"time"
)

const address = "127.0.0.1:8080"

func lanAddress(ip string) (string, error) {
	addr, err := netip.ParseAddr(ip)
	if err != nil || !addr.Is4() || !addr.IsPrivate() {
		return "", net.InvalidAddrError("请指定本机的局域网 IPv4 地址")
	}
	return net.JoinHostPort(addr.String(), "8080"), nil
}

type endpoint struct {
	listener net.Listener
	handler  http.Handler
}

// 两个监听器一起退出。给在途的进度写入留出时间，避免长视频连接拖住退出。
func serve(ctx context.Context, endpoints ...endpoint) error {
	servers := make([]*http.Server, 0, len(endpoints))
	done := make(chan error, len(endpoints))
	for _, ep := range endpoints {
		srv := &http.Server{Handler: ep.handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384, ErrorLog: log.New(io.Discard, "", 0)}
		servers = append(servers, srv)
		go func() { done <- srv.Serve(ep.listener) }()
	}
	var result error
	select {
	case <-ctx.Done():
	case <-done:
		result = errors.New("服务监听已中断")
	}
	stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	closed := make(chan struct{}, len(servers))
	for _, srv := range servers {
		go func() {
			if srv.Shutdown(stop) != nil {
				_ = srv.Close()
			}
			closed <- struct{}{}
		}()
	}
	for range servers {
		<-closed
	}
	return result
}

// 本机免配对只适用于单独绑定的回环监听器，不能由局域网请求头选择。
func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Host != address && r.Host != "localhost:8080") || !sameSiteRequest(w, r) {
			fail(w, 403)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	if len(os.Args) == 2 && os.Args[1] == "move-receiver" {
		return runMoveReceiver()
	}
	if len(os.Args) == 3 && os.Args[1] == "console" {
		return runPanel(os.Args[2])
	}
	media := flag.String("media", "", "只读媒体目录")
	sharedOnly := flag.Bool("shared-only", false, "只共享管理员选择的子目录，未选择时媒体库为空")
	byVolume := flag.Bool("volume-library", false, "按卷 UUID 隔离媒体库、配对和进度")
	whole := flag.Bool("whole-volume", false, "将指定 UUID 的媒体盘作为完整媒体库，启动后扫描一次")
	data := flag.String("data", "", "独立数据目录")
	lan := flag.String("lan", "", "可选，额外监听本机指定的私有 IPv4 地址，局域网设备必须配对")
	uuid := flag.String("volume-uuid", "", "macOS / Linux 可选，仅接受指定的外接媒体卷")
	control := flag.Bool("control", false, "Linux 后台模式，配合 -lan 启用同用户本机 ctl 命令")
	hosted := flag.Bool("hosted", false, "局域网管理入口交给独立 HTTPS 控制台")
	flag.Parse()
	if flag.NFlag() == 0 && flag.NArg() == 2 && flag.Arg(0) == "smart-snapshot" {
		return smartSnapshot(flag.Arg(1))
	}
	if flag.NArg() > 0 {
		if flag.Arg(0) != "ctl" || flag.NFlag() != 0 {
			return errors.New("管理命令用法：liteplay ctl admin | pair | devices | revoke 编号")
		}
		return runControl(flag.Args()[1:], os.Stdout)
	}
	if *control && *lan == "" {
		return errors.New("-control 需要显式指定 -lan 私网地址")
	}
	if *whole && (*sharedOnly || *uuid == "") {
		return errors.New("整盘模式需要 -volume-uuid，不能同时使用 -shared-only")
	}
	var volumeID string
	if *byVolume {
		if *uuid == "" {
			return errors.New("-volume-library 需要 -volume-uuid")
		}
		volumeID = *uuid
	}
	s, err := newLibraryServer(*media, *data, volumeID)
	if err != nil {
		return err
	}
	defer s.db.Close()
	defer s.scan.stop()
	if *sharedOnly {
		if err := s.restrictSharing(); err != nil {
			return errors.New("无法启用仅共享子目录模式")
		}
	}
	if err := s.volume.configure(*uuid); err != nil {
		return err
	}
	if *whole {
		// 本次运行覆盖目录选择，不清空原库设置、媒体 ID 和进度。
		s.selected.Store(&libraryScope{single: ".", paths: []string{"."}, whole: true})
	}
	local, err := net.Listen("tcp4", address)
	if err != nil {
		return errors.New("本机 8080 端口不可用")
	}
	defer local.Close()
	gate := newAccess(s)
	if *hosted {
		s.versions, err = newRenditions(s, *data)
		if err != nil {
			log.Print("副本目录或队列不可用，保留原画播放")
		}
	}
	if *hosted && os.Getenv("LITEPLAY_MOVE_FD") != "" {
		if conn, err := inheritedMoveConn(); err == nil {
			gate.move = newMoveProxy(conn, os.Getenv("LITEPLAY_RELAY_DIR"), s.playing)
			s.vault = gate.move.vault
			defer gate.move.close()
		} else {
			log.Print("视频搬移助手不可用，播放继续")
		}
	}
	endpoints := []endpoint{{local, localOnly(http.HandlerFunc(gate.localHTTP))}}
	if *lan != "" {
		target, err := lanAddress(*lan)
		if err != nil {
			return err
		}
		listener, err := net.Listen("tcp4", target)
		if err != nil {
			return errors.New("无法绑定指定局域网地址，请检查网卡地址及端口")
		}
		defer listener.Close()
		gate.host = target
		if *hosted {
			gate.consoleURL = "https://" + net.JoinHostPort(*lan, "8443") + "/"
		}
		endpoints = append(endpoints, endpoint{listener, gate})
		log.Printf("仅限可信家庭网络，局域网地址 http://%s，使用明文 HTTP", target)
		if *control {
			closeControl, err := startControl(gate)
			if err != nil {
				return err
			}
			defer closeControl()
			log.Print("已启用本机管理，请以服务用户运行 liteplay ctl admin、pair、devices 或 revoke 编号")
		} else {
			log.Print("在本终端输入 pair 生成配对码，devices 列出设备，revoke 编号 撤销设备")
		}
	}
	if !*control {
		log.Print("在本终端输入 admin 获取一次性管理码")
		go gate.console(os.Stdin, os.Stdout)
	}
	if gate.host != "" {
		log.Printf("局域网管理页 http://%s/admin/", gate.host)
	}
	log.Printf("本机管理页 http://%s/admin/", address)
	log.Printf("LitePlay 本机地址 http://%s", address)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if s.vault != nil {
		c, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); s.recycleLoop(c) }()
		defer func() { cancel(); <-done }()
	}
	if s.versions != nil {
		worker, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); s.versions.loop(worker) }()
		defer func() { cancel(); <-done }()
	}
	if dir := os.Getenv("LITEPLAY_RELAY_DIR"); *hosted && *lan != "" && dir != "" {
		go gate.watchRemote(ctx, dir, *lan)
	}
	if *whole {
		s.startScan()
	}
	return serve(ctx, endpoints...)
}
