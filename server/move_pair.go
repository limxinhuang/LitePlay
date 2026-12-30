package main

import (
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"liteplay/server/internal/moveproto"
)

// Pending requests exist only on the network side of the receiver bridge.
// Never hold the receiver or a database transaction while waiting for a person.
type movePairs struct {
	sync.Mutex
	waiting map[string]chan []byte
	last    time.Time
}

func (m *moveService) waitForApproval(w http.ResponseWriter, r *http.Request) {
	m.pairs.wait(w, r, moveproto.PairCode)
}

func (p *movePairs) wait(w http.ResponseWriter, r *http.Request, codeFn func(*tls.ConnectionState) (string, error)) {
	code, err := codeFn(r.TLS)
	if err != nil || r.Method != "POST" || r.ContentLength != 0 || r.URL.RawQuery != "" ||
		len(r.Header.Values("Authorization")) != 0 || r.Header.Get("Content-Encoding") != "" || len(r.TransferEncoding) > 0 {
		fail(w, 400)
		return
	}
	p.Lock()
	if len(p.waiting) >= 4 || p.waiting[code] != nil || time.Since(p.last) < time.Second {
		p.Unlock()
		fail(w, 429)
		return
	}
	p.last = time.Now()
	if p.waiting == nil {
		p.waiting = make(map[string]chan []byte)
	}
	done := make(chan []byte, 1)
	p.waiting[code] = done
	p.Unlock()
	defer func() {
		p.Lock()
		if p.waiting[code] == done {
			delete(p.waiting, code)
		}
		p.Unlock()
	}()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Connection", "close")
	control := http.NewResponseController(w)
	beat := time.NewTicker(25 * time.Second)
	defer beat.Stop()
	expiry := time.NewTimer(moveproto.PairLifetime)
	defer expiry.Stop()
	for {
		_ = control.SetWriteDeadline(time.Now().Add(8 * time.Second))
		if _, err := w.Write([]byte(" ")); err != nil || control.Flush() != nil {
			return
		}
		_ = control.SetWriteDeadline(time.Time{})
		select {
		case <-beat.C:
			continue
		case <-expiry.C:
			return
		case <-r.Context().Done():
			return
		case data := <-done:
			_ = control.SetWriteDeadline(time.Now().Add(8 * time.Second))
			if len(data) > 0 {
				_, _ = w.Write(data)
			}
			return
		}
	}
}

// Only called after the panel has checked the admin session and CSRF header.
// The public endpoint has no lookup by code, no list and no approval operation.
func (a *access) approveComputer(w http.ResponseWriter, r *http.Request, q adminMoveRequest, desktop bool) {
	m := a.move
	p := &m.pairs
	if desktop {
		p = &a.desktopPairs
		q.Alias = strings.TrimSpace(q.Alias)
		if !validName(q.Alias) || len(q.PairCode) != 8 {
			fail(w, 400)
			return
		}
	}
	p.Lock()
	ch := p.waiting[q.PairCode]
	delete(p.waiting, q.PairCode)
	p.Unlock()
	if ch == nil {
		if desktop {
			// Older clients and computers that already have a player may
			// request just the transfer grant. Never upgrade a legacy request.
			a.approveComputer(w, r, q, false)
			return
		}
		fail(w, 410)
		return
	}
	out := &moveReply{headers: make(http.Header), status: 200}
	a.moveAdmin(out, r, "move-enroll", q)
	var binding moveproto.Binding
	if out.status != 200 || json.Unmarshal(out.Bytes(), &binding) != nil || binding.Secret == "" {
		ch <- nil
		if out.status >= 400 {
			fail(w, out.status)
		} else {
			fail(w, 503)
		}
		return
	}
	if desktop {
		// Both credentials travel on the same live connection. A playback-only
		// code or an existing player token can never be exchanged for a writer.
		route := a.route.Load()
		if route == nil || binding.Certificate != base64.StdEncoding.EncodeToString(route.Certificate) ||
			binding.RelayHost != route.IP || binding.RelayPort != route.Port {
			ch <- nil
			fail(w, 409)
			return
		}
		_, token, status := a.issueDevice(q.Alias)
		if status != 201 {
			ch <- nil
			fail(w, status)
			return
		}
		data, _ := json.Marshal(map[string]any{"binding": binding, "player": map[string]any{
			"ip": route.lan, "token": token, "relay": route,
		}})
		ch <- data
	} else {
		ch <- out.Bytes()
	}
	reply(w, 200, map[string]string{"fingerprint": binding.Fingerprint})
}

// Playback has its own pending requests and device rows. No upload, share
// or management privilege is granted. The panel never receives the token.
func (a *access) approvePlayer(w http.ResponseWriter, name, code string) {
	name = strings.TrimSpace(name)
	if !validName(name) || len(code) != 8 {
		fail(w, 400)
		return
	}
	route := a.route.Load()
	if route == nil {
		fail(w, 409)
		return
	}
	p := &a.viewPairs
	p.Lock()
	ch := p.waiting[code]
	delete(p.waiting, code)
	p.Unlock()
	if ch == nil {
		fail(w, 410)
		return
	}
	_, token, status := a.issueDevice(name)
	if status != 201 {
		ch <- nil
		fail(w, status)
		return
	}
	data, _ := json.Marshal(map[string]any{"ip": route.lan, "token": token, "relay": route})
	ch <- data
	reply(w, 200, map[string]string{"fingerprint": moveproto.Fingerprint(route.Certificate)})
}
