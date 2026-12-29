package main

import (
	"encoding/json"
	"net/http"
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
	code, err := moveproto.PairCode(r.TLS)
	if err != nil || r.Method != "POST" || r.ContentLength != 0 || r.URL.RawQuery != "" ||
		len(r.Header.Values("Authorization")) != 0 || r.Header.Get("Content-Encoding") != "" || len(r.TransferEncoding) > 0 {
		fail(w, 400)
		return
	}
	p := &m.pairs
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
func (a *access) approveComputer(w http.ResponseWriter, r *http.Request, q adminMoveRequest) {
	m := a.move
	p := &m.pairs
	p.Lock()
	ch := p.waiting[q.PairCode]
	delete(p.waiting, q.PairCode)
	p.Unlock()
	if ch == nil {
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
	ch <- out.Bytes()
	reply(w, 200, map[string]string{"fingerprint": binding.Fingerprint})
}
