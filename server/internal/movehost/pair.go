package movehost

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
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
	return waitApproval(ctx, address, ready, moveproto.Root+"/pair")
}

// WaitPlayer uses a distinct TLS comparison code and never enrolls a transfer device.
func WaitPlayer(ctx context.Context, address string, ready func(PairInfo)) ([]byte, error) {
	return waitApproval(ctx, address, ready, moveproto.PlayerPairPath)
}

type DesktopGrant struct {
	Player  json.RawMessage `json:"player"`
	Binding json.RawMessage `json:"binding"`
}

func WaitDesktop(ctx context.Context, address string, ready func(PairInfo)) (DesktopGrant, error) {
	var grant DesktopGrant
	raw, err := waitApproval(ctx, address, ready, moveproto.DesktopPairPath)
	if err != nil {
		return grant, err
	}
	err = json.Unmarshal(raw, &grant)
	return grant, err
}

func waitApproval(ctx context.Context, address string, ready func(PairInfo), path string) ([]byte, error) {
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
	codeFn := moveproto.PairCode
	limit := moveproto.MaxBindingBytes
	switch path {
	case moveproto.PlayerPairPath:
		codeFn = moveproto.PlayerCode
	case moveproto.DesktopPairPath:
		codeFn = moveproto.DesktopCode
		limit *= 2
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "https://"+address+path, nil)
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
	code, err := codeFn(resp.TLS)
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
			if body.Len()+len(b) > limit {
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
	player, binding := raw, raw
	if path == moveproto.DesktopPairPath {
		var grant DesktopGrant
		if json.Unmarshal(raw, &grant) != nil {
			return nil, errPair
		}
		player, binding = grant.Player, grant.Binding
	}
	if path == moveproto.PlayerPairPath || path == moveproto.DesktopPairPath {
		var profile struct {
			IP, Token string
			Relay     struct {
				IP          string
				Port        int
				Certificate []byte
			}
		}
		if json.Unmarshal(player, &profile) != nil || profile.Relay.IP != host || profile.Relay.Port != n ||
			!bytes.Equal(profile.Relay.Certificate, der) || net.ParseIP(profile.IP).To4() == nil {
			return nil, errPair
		}
		if token, e := base64.RawURLEncoding.DecodeString(profile.Token); e != nil || len(token) != 32 {
			return nil, errPair
		}
		if path == moveproto.PlayerPairPath {
			return raw, nil
		}
	}
	b, err := moveproto.ParseBinding(binding, time.Now().UnixMilli())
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

// StageDesktop is called in-process only. Serialize with pipe pairing and
// never replace an existing transfer device, even when a late approval arrives.
func (h *Host) StageDesktop(g DesktopGrant, save func(enrollment string) error) error {
	h.bindingMu.Lock()
	defer h.bindingMu.Unlock()
	h.mu.Lock()
	blocked := h.closed || h.pair != nil
	for _, j := range h.jobs {
		if j.state == "running" || j.state == "queued" {
			blocked = true
		}
	}
	h.mu.Unlock()
	if blocked {
		return errPair
	}
	var b moveproto.Binding
	if json.Unmarshal(g.Binding, &b) != nil || b.Enrollment == "" {
		return errPair
	}
	if _, err := h.Engine.LoadBinding(); err == nil {
		return errPair
	}
	st, err := h.Engine.AcceptPair(g.Binding)
	if err == nil && st.Enrolled && st.NeedsReview {
		err = save(st.Binding.Enrollment)
		if err == nil {
			return nil
		}
	}
	if current, e := h.Engine.LoadBinding(); e == nil && current.NeedsReview && current.Binding.Enrollment == b.Enrollment {
		_ = h.Engine.Forget()
	}
	return errPair
}

// A cancelled review may only discard its own unconfirmed transfer binding.
func (h *Host) ReviewDesktop(enrollment, fingerprint string, approve bool) error {
	h.bindingMu.Lock()
	defer h.bindingMu.Unlock()
	st, err := h.Engine.LoadBinding()
	if err != nil || enrollment == "" || st.Binding.Enrollment != enrollment || fingerprint == "" ||
		st.Binding.Fingerprint != fingerprint || !st.Enrolled {
		return errPair
	}
	if !st.NeedsReview {
		if approve {
			return nil
		}
		return errPair
	}
	if !approve {
		return h.Engine.Forget()
	}
	_, err = h.Engine.ConfirmPair(fingerprint)
	return err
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
