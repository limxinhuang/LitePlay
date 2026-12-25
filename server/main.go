package main

import (
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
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

func serve(listener net.Listener, handler http.Handler) error {
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384, ErrorLog: log.New(io.Discard, "", 0)}
	return srv.Serve(listener)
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
	media := flag.String("media", "", "只读媒体目录")
	data := flag.String("data", "", "独立数据目录")
	lan := flag.String("lan", "", "可选，额外监听本机指定的私有 IPv4 地址，局域网设备必须配对")
	flag.Parse()
	s, err := newServer(*media, *data)
	if err != nil {
		log.Fatal(err)
	}
	defer s.db.Close()
	local, err := net.Listen("tcp4", address)
	if err != nil {
		log.Fatal("本机 8080 端口不可用")
	}
	defer local.Close()
	if *lan != "" {
		target, err := lanAddress(*lan)
		if err != nil {
			log.Fatal(err)
		}
		listener, err := net.Listen("tcp4", target)
		if err != nil {
			log.Fatal("无法绑定指定局域网地址，请检查网卡地址及端口")
		}
		defer listener.Close()
		gate := newAccess(s)
		gate.host = target
		go func() {
			if serve(listener, gate) != nil {
				log.Fatal("局域网服务已中断")
			}
		}()
		log.Printf("仅限可信家庭网络，局域网地址 http://%s，使用明文 HTTP", target)
		log.Print("在本终端输入 pair 生成配对码，devices 列出设备，revoke 编号 撤销设备")
		go gate.console(os.Stdin, os.Stdout)
	}
	log.Printf("LitePlay 本机地址 http://%s", address)
	if serve(local, localOnly(s)) != nil {
		log.Fatal("本机服务已中断")
	}
}
