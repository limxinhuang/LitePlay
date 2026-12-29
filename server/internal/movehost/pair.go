package movehost

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"liteplay/server/internal/moveproto"
	"liteplay/server/internal/relay"
)

type PairInfo struct {
	State       string `json:"state"`
	Code        string `json:"code,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Expires     int64  `json:"expires,omitempty"`
}
type pairSession struct {
	info   PairInfo
	cancel context.CancelFunc
}

var errPair = errors.New("配对连接未建立")

// WaitPair opens an isolated, credential-free TLS connection. The private
// origin has no public CA. Check its IP, expiry and key usage, then require
// out-of-band matching on the authenticated home panel before importing it.
// No redirects, automatic enrollment, cookies or persisted trust on discovery.
func WaitPair(ctx context.Context, address string, ready func(PairInfo)) ([]byte, error) {
	host, port, err := net.SplitHostPort(address)
	n, _ := strconv.Atoi(port)
	if err != nil || net.ParseIP(host).To4() == nil || !relay.ValidPort(n) || strconv.Itoa(n) != port {
		return nil, errPair
	}
	t := &http.Transport{DisableCompression: true, DisableKeepAlives: true, ResponseHeaderTimeout: 10 * time.Second,
		DialContext: (&net.Dialer{Timeout: 7 * time.Second}).DialContext, TLSHandshakeTimeout: 7 * time.Second,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true, VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) != 1 || cs.PeerCertificates[0].IsCA {
				return errPair
			}
			leaf := cs.PeerCertificates[0]
			roots := x509.NewCertPool()
			roots.AddCert(leaf)
			_, e := leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: roots})
			return e
		}}}
	defer t.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, moveproto.PairLifetime)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", "https://"+address+moveproto.Root+"/pair", nil)
	if err != nil {
		return nil, errPair
	}
	resp, err := t.RoundTrip(req)
	if err != nil {
		return nil, errPair
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, errPair
	}
	code, err := moveproto.PairCode(resp.TLS)
	if err != nil {
		return nil, errPair
	}
	der := resp.TLS.PeerCertificates[0].Raw
	ready(PairInfo{State: "waiting", Code: code, Fingerprint: moveproto.Fingerprint(der), Expires: time.Now().Add(moveproto.PairLifetime).UnixMilli()})
	// The broker has an idle timeout. Heartbeat whitespace is not part of the binding.
	idle := time.AfterFunc(75*time.Second, cancel)
	defer idle.Stop()
	var body bytes.Buffer
	var buf [2048]byte
	for {
		count, e := resp.Body.Read(buf[:])
		if count > 0 {
			idle.Reset(75 * time.Second)
			b := buf[:count]
			if body.Len() == 0 {
				b = bytes.TrimLeft(b, " ")
			}
			if body.Len()+len(b) > moveproto.MaxBindingBytes {
				return nil, errPair
			}
			body.Write(b)
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, errPair
		}
	}
	raw := body.Bytes()
	b, err := moveproto.ParseBinding(raw, time.Now().UnixMilli())
	if err != nil || b.RelayHost != host || b.RelayPort != n || b.Certificate != base64.StdEncoding.EncodeToString(der) {
		return nil, errPair
	}
	return raw, nil
}

func (h *Host) clearPair() {
	if h.pair != nil {
		h.pair.cancel()
		h.pair = nil
	}
}
func (h *Host) pairRequest(req *Request) *Response {
	h.mu.Lock()
	defer h.mu.Unlock()
	if req.Op == "pair-cancel" {
		h.clearPair()
	}
	if req.Op == "pair-start" {
		if h.closed {
			return failResp(req.RequestID, CodeBusy, "后台已关闭")
		}
		if _, err := h.Engine.LoadBinding(); err == nil {
			return failResp(req.RequestID, CodeBusy, "这台电脑已经配对")
		}
		if h.PairAddress == "" {
			return failResp(req.RequestID, CodeEngine, "此安装包没有中转地址，请用文件绑定")
		}
		h.clearPair()
		ctx, cancel := context.WithCancel(h.ctx)
		session := &pairSession{cancel: cancel, info: PairInfo{State: "connecting"}}
		h.pair = session
		h.wg.Add(1)
		go func() {
			defer h.wg.Done()
			defer cancel()
			raw, err := WaitPair(ctx, h.PairAddress, func(i PairInfo) { h.mu.Lock(); session.info = i; h.mu.Unlock() })
			h.bindingMu.Lock()
			defer h.bindingMu.Unlock()
			h.mu.Lock()
			if h.pair != session || h.closed {
				h.mu.Unlock()
				return
			}
			if err != nil {
				session.info = PairInfo{State: "failed"}
				h.mu.Unlock()
				return
			}
			for _, j := range h.jobs {
				if j.state == "running" || j.state == "queued" {
					session.info = PairInfo{State: "failed"}
					h.mu.Unlock()
					return
				}
			}
			clear(h.previews)
			h.mu.Unlock()
			_, err = h.Engine.AcceptPair(raw)
			h.mu.Lock()
			defer h.mu.Unlock()
			if err != nil {
				session.info = PairInfo{State: "failed"}
				return
			}
			session.info.State = "approved"
			session.info.Expires = 0
		}()
	}
	info := PairInfo{State: "idle"}
	if h.pair != nil {
		info = h.pair.info
		if info.Expires > 0 && info.Expires <= time.Now().UnixMilli() {
			h.clearPair()
			info = PairInfo{State: "failed"}
		}
	}
	return &Response{RequestID: req.RequestID, Code: CodeOK, Pair: &info}
}

func (h *Host) confirmPair(req *Request) *Response {
	h.mu.Lock()
	h.clearPair()
	h.mu.Unlock()
	st, err := h.Engine.ConfirmPair(req.Confirm)
	if err != nil {
		return engineFail(req.RequestID, err)
	}
	return &Response{RequestID: req.RequestID, Code: CodeOK, Binding: st}
}
