package relay

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"net"
	"strconv"
	"time"
)

// One installation, one authorized origin. No target addresses or HTTP parsing
// in the broker. Only a new origin connection begins with 'R'; client traffic
// starts with a regular TLS handshake, terminated exclusively by the Pi.
// 老绑定没有 Port，沿用原中转端口。家庭直连端口保持独立。
func ValidPort(port int) bool { return port == 7099 || port == 18083 || port == 18093 }
func (link Link) RelayPort() int {
	if link.Port == 0 {
		return 7099
	}
	return link.Port
}
func (link Link) Address() string { return net.JoinHostPort(link.IP, strconv.Itoa(link.RelayPort())) }

type Link struct {
	Port        int `json:"Port,omitempty"`
	IP          string
	Certificate []byte
	Token       []byte
}
type Identity struct {
	DER, Key []byte
}

func NewIdentity(ips ...net.IP) (Identity, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return Identity{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return Identity{}, err
	}
	// Android curl rejects an empty issuer, even with a trusted IP SAN.
	template := x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "LitePlay"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(3, 0, 0),
		IPAddresses: ips, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, key.Public(), key)
	if err != nil {
		return Identity{}, err
	}
	priv, err := x509.MarshalPKCS8PrivateKey(key)
	return Identity{der, priv}, err
}
func (i Identity) TLS() (*tls.Config, error) {
	key, err := x509.ParsePKCS8PrivateKey(i.Key)
	if err != nil {
		return nil, err
	}
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{{Certificate: [][]byte{i.DER}, PrivateKey: key}}}, nil
}
func (link Link) TLS() (*tls.Config, error) {
	cert, err := x509.ParseCertificate(link.Certificate)
	if err != nil || !ValidPort(link.RelayPort()) || len(link.Token) != 32 || cert.IsCA || cert.VerifyHostname(link.IP) != nil {
		return nil, errors.New("invalid binding")
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	return &tls.Config{RootCAs: roots, ServerName: link.IP, MinVersion: tls.VersionTLS13}, nil
}

type Credentials struct {
	Identity Identity
	Digest   [32]byte
}

func Generate(ip string) (Credentials, Link, error) {
	identity, err := NewIdentity(net.ParseIP(ip))
	token := make([]byte, 32)
	rand.Read(token)
	return Credentials{identity, sha256.Sum256(token)}, Link{IP: ip, Certificate: identity.DER, Token: token}, err
}

type broker struct {
	tls     *tls.Config
	digest  [32]byte
	waiting chan net.Conn
	slots   chan struct{}
}

// Let TCP backpressure regulate each direction independently. Keep buffering
// bounded and refresh the idle deadline for both halves of an active stream.
func forward(dst, src net.Conn) {
	defer dst.Close()
	defer src.Close()
	buf := make([]byte, 32<<10)
	for {
		src.SetReadDeadline(time.Now().Add(90 * time.Second))
		n, err := src.Read(buf)
		if n > 0 {
			dst.SetReadDeadline(time.Now().Add(90 * time.Second))
			dst.SetWriteDeadline(time.Now().Add(30 * time.Second))
			if _, e := dst.Write(buf[:n]); e != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}
func (b *broker) handle(raw net.Conn) {
	defer func() { <-b.slots }()
	raw.SetDeadline(time.Now().Add(7 * time.Second))
	var tag [1]byte
	if _, err := io.ReadFull(raw, tag[:]); err != nil {
		raw.Close()
		return
	}
	switch tag[0] {
	case 'R':
		c := tls.Server(raw, b.tls)
		var token [32]byte
		if _, err := io.ReadFull(c, token[:]); err != nil {
			raw.Close()
			return
		}
		sum := sha256.Sum256(token[:])
		if subtle.ConstantTimeCompare(sum[:], b.digest[:]) != 1 {
			raw.Close()
			return
		}
		if _, err := c.Write([]byte{1}); err != nil {
			raw.Close()
			return
		}
		select {
		case b.waiting <- c:
			return
		case <-time.After(50 * time.Second):
			raw.Close()
		}
	case 22:
		defer raw.Close()
		deadline := time.After(1500 * time.Millisecond)
		for {
			select {
			case origin := <-b.waiting:
				origin.SetDeadline(time.Now().Add(3 * time.Second))
				if _, err := origin.Write([]byte{2, 22}); err != nil {
					origin.Close()
					continue
				}
				if _, err := io.ReadFull(origin, tag[:]); err != nil || tag[0] != 3 {
					origin.Close()
					continue
				}
				defer origin.Close()
				origin.SetDeadline(time.Time{})
				raw.SetDeadline(time.Time{})
				done := make(chan struct{})
				go func() { forward(origin, raw); close(done) }()
				forward(raw, origin)
				<-done
				return
			case <-deadline:
				return
			}
		}
	default:
		raw.Close()
	}
}

func (c Credentials) Serve(l net.Listener) error {
	conf, err := c.Identity.TLS()
	if err != nil {
		return err
	}
	b := &broker{tls: conf, digest: c.Digest, waiting: make(chan net.Conn), slots: make(chan struct{}, 40)}
	for {
		raw, err := l.Accept()
		if err != nil {
			return err
		}
		select {
		case b.slots <- struct{}{}:
			go b.handle(raw)
		default:
			raw.Close()
		}
	}
}

// Acquire one client connection. The outer TLS connection authenticates
// the relay before sending the binding credential. Inner TLS stays opaque.
func (link Link) Acquire(ctx context.Context, addr string, ready func()) (net.Conn, error) {
	conf, err := link.TLS()
	if err != nil {
		return nil, err
	}
	raw, err := (&net.Dialer{Timeout: 6 * time.Second}).DialContext(ctx, "tcp4", addr)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			raw.Close()
		}
	}()
	cancel := context.AfterFunc(ctx, func() { raw.Close() })
	defer cancel()
	raw.SetDeadline(time.Now().Add(8 * time.Second))
	if _, err = raw.Write([]byte{'R'}); err != nil {
		return nil, err
	}
	conn := tls.Client(raw, conf)
	if _, err = conn.Write(link.Token); err != nil {
		return nil, err
	}
	var tag [1]byte
	if _, err = io.ReadFull(conn, tag[:]); err != nil || tag[0] != 1 {
		return nil, errors.New("binding rejected")
	}
	ready()
	raw.SetDeadline(time.Now().Add(56 * time.Second))
	if _, err = io.ReadFull(conn, tag[:]); err != nil || tag[0] != 2 {
		return nil, errors.New("reservation expired")
	}
	if _, err = conn.Write([]byte{3}); err != nil {
		return nil, err
	}
	raw.SetDeadline(time.Time{})
	ok = true
	return conn, nil
}
