package relay

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"os"
	"testing"
	"time"
)

func TestBridge(t *testing.T) {
	var pair Link
	var address string
	if path := os.Getenv("LITEPLAY_TEST_LINK"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(data, &pair) != nil {
			t.Fatal("test link")
		}
		address = pair.Address()
		if os.Getenv("LITEPLAY_TEST_LOCAL") == "1" {
			address = "127.0.0.1:7099"
		}
	} else {
		creds, link, e := Generate("127.0.0.1")
		if e != nil {
			t.Fatal(e)
		}
		pair = link
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		defer l.Close()
		address = l.Addr().String()
		go creds.Serve(l)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	bad := pair
	bad.Token = make([]byte, 32)
	if _, err := bad.Acquire(ctx, address, func() { t.Error("unauthorized") }); err == nil {
		t.Fatal("rejected token")
	}
	id, err := NewIdentity(net.ParseIP(pair.IP))
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(id.DER)
	if err != nil || leaf.Issuer.String() == "" || leaf.VerifyHostname(pair.IP) != nil {
		t.Fatal("missing issuer or IP SAN")
	}
	server, err := id.TLS()
	if err != nil {
		t.Fatal(err)
	}
	trusted := pair
	trusted.Certificate = id.DER
	client, err := trusted.TLS()
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan bool, 1)
	done := make(chan bool, 1)
	go func() {
		c, err := pair.Acquire(ctx, address, func() { ready <- true })
		if err != nil {
			done <- false
			return
		}
		defer c.Close()
		peer := tls.Server(c, server)
		defer peer.Close()
		peer.SetDeadline(time.Now().Add(10 * time.Second))
		if peer.Handshake() != nil {
			done <- false
			return
		}
		data := bytes.Repeat([]byte("0123456789abcdef"), 8192)
		_, err = peer.Write(data)
		done <- err == nil
	}()
	select {
	case <-ready:
	case <-done:
		t.Fatal("origin blocked")
	case <-ctx.Done():
		t.Fatal("timeout")
	}
	guest, err := tls.DialWithDialer(&net.Dialer{Timeout: 7 * time.Second}, "tcp4", address, client)
	if err != nil {
		t.Fatal("client TLS failed")
	}
	defer guest.Close()
	guest.SetDeadline(time.Now().Add(6 * time.Second))
	data := make([]byte, 131072)
	if _, err = io.ReadFull(guest, data); err != nil || !bytes.Equal(data, bytes.Repeat([]byte("0123456789abcdef"), 8192)) || !<-done {
		t.Fatal("mismatch")
	}
}

func TestRelayPorts(t *testing.T) {
	_, link, err := Generate("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if link.Address() != "127.0.0.1:7099" {
		t.Fatal("legacy binding")
	}
	for _, port := range []int{7099, 18083, 18093, 1, 8443, -1, 65536} {
		link.Port = port
		_, err = link.TLS()
		if (err == nil) != (port == 7099 || port == 18083 || port == 18093) {
			t.Fatal(port)
		}
	}
}
