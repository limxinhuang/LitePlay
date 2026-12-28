package main

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestGracefulShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	check(t, err)
	defer listener.Close()
	entered, release := make(chan struct{}), make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		w.WriteHeader(204)
	})
	finished := make(chan error, 1)
	go func() { finished <- serve(ctx, endpoint{listener, handler}) }()
	result := make(chan int, 1)
	go func() {
		client := http.Client{Timeout: 4 * time.Second}
		res, err := client.Get("http://" + listener.Addr().String())
		if err != nil {
			result <- 0
			return
		}
		res.Body.Close()
		result <- res.StatusCode
	}()
	select {
	case <-entered:
	case <-time.After(4 * time.Second):
		close(release)
		t.Fatal("request timeout")
	}
	cancel()
	select {
	case <-finished:
		close(release)
		t.Fatal("interrupted in-flight handler")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if <-result != 204 {
		t.Fatal("response not drained")
	}
	check(t, <-finished)
}
