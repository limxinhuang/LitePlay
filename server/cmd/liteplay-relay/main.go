package main

import (
	"encoding/json"
	"fmt"
	"io"
	"liteplay/server/internal/relay"
	"net"
	"os"
	"runtime/debug"
)

func write(name string, v any) error {
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	return json.NewEncoder(f).Encode(v)
}
func run() error {
	if len(os.Args) == 3 && os.Args[1] == "init" && net.ParseIP(os.Args[2]).To4() != nil {
		c, l, err := relay.Generate(os.Args[2])
		if err != nil {
			return err
		}
		if err := write("broker.json", c); err != nil {
			return err
		}
		return write("LitePlay.lpr", l)
	}
	if len(os.Args) != 1 {
		return fmt.Errorf("arguments")
	}
	var c relay.Credentials
	if err := json.NewDecoder(io.LimitReader(os.Stdin, 8192)).Decode(&c); err != nil {
		return err
	}
	os.Stdin.Close()
	debug.SetMemoryLimit(96 << 20)
	l, err := net.Listen("tcp4", ":7099")
	if err != nil {
		return err
	}
	defer l.Close()
	return c.Serve(l)
}
func main() {
	if run() != nil {
		fmt.Fprintln(os.Stderr, "LitePlay relay unavailable")
		os.Exit(1)
	}
}
