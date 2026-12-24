package main

import (
	"flag"
	"io"
	"log"
	"net/http"
	"time"
)

const address = "127.0.0.1:8080"

func main() {
	media := flag.String("media", "", "只读媒体目录")
	data := flag.String("data", "", "独立数据目录")
	flag.Parse()
	s, err := newServer(*media, *data)
	if err != nil {
		log.Fatal(err)
	}
	defer s.db.Close()
	srv := http.Server{Addr: address, Handler: s, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	log.Printf("LitePlay M1 启动地址 http://%s", address)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal("本地服务启动失败或已中断，请检查端口 8080")
	}
}
