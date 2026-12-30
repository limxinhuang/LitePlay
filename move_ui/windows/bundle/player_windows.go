package main

import (
	"context"
	"encoding/json"
	"errors"
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"liteplay/server/internal/movehost"
	"liteplay/server/internal/winvault"
)

// The in-process channel is separate from the upload pipe. An approved
// profile must survive a restart, but cannot be read before fingerprint review.
type playerRecord struct {
	Pending    string
	Profile    string
	Enrollment string
}
type playerDevice struct {
	host    *movehost.Host
	mu      sync.Mutex
	wg      sync.WaitGroup
	path    string
	session *movehost.PairInfo
	cancel  context.CancelFunc
}

func (p *playerDevice) save(record playerRecord) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	sealed, err := winvault.Protect(raw)
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(p.path), ".play-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(sealed)
	closeErr := temp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(temp.Name(), p.path)
}
func (p *playerDevice) read() (r playerRecord, err error) {
	raw, err := os.ReadFile(p.path)
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	raw, err = winvault.Unprotect(raw)
	if err != nil {
		return r, err
	}
	err = json.Unmarshal(raw, &r)
	return
}
func (p *playerDevice) stop() {
	p.mu.Lock()
	p.clear()
	p.mu.Unlock()
	p.wg.Wait()
}
func (p *playerDevice) clear() {
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	p.session = nil
}
func (p *playerDevice) start(desktop bool) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &movehost.PairInfo{State: "connecting"}
	p.cancel, p.session = cancel, s
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		defer cancel()
		ready := func(info movehost.PairInfo) {
			p.mu.Lock()
			defer p.mu.Unlock()
			if p.session == s {
				*s = info
			}
		}
		if desktop {
			grant, err := movehost.WaitDesktop(ctx, bundledAddress, ready)
			if err == nil && ctx.Err() == nil {
				err = p.host.StageDesktop(grant, func(id string) error {
					p.mu.Lock()
					defer p.mu.Unlock()
					if p.session != s || ctx.Err() != nil {
						return context.Canceled
					}
					return p.save(playerRecord{Pending: s.Fingerprint, Profile: string(grant.Player), Enrollment: id})
				})
			}
			p.mu.Lock()
			defer p.mu.Unlock()
			if p.session == s {
				if err != nil || ctx.Err() != nil {
					*s = movehost.PairInfo{State: "failed"}
				} else {
					*s = movehost.PairInfo{State: "review", Fingerprint: s.Fingerprint}
				}
			}
			return
		}
		data, err := movehost.WaitPlayer(ctx, bundledAddress, ready)
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.session != s {
			return
		}
		if err != nil || p.save(playerRecord{Pending: s.Fingerprint, Profile: string(data)}) != nil {
			*s = movehost.PairInfo{State: "failed"}
		} else {
			*s = movehost.PairInfo{State: "review", Fingerprint: s.Fingerprint}
		}
	}()
}

func (p *playerDevice) handle(method, arg string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if method == "forget" {
		p.clear()
		if r, err := p.read(); err == nil && r.Pending != "" && r.Enrollment != "" {
			if p.host == nil || p.host.ReviewDesktop(r.Enrollment, r.Pending, false) != nil {
				return "", false
			}
		}
		err := os.Remove(p.path)
		return "", err == nil || errors.Is(err, os.ErrNotExist)
	}
	if method == "write" {
		if r, err := p.read(); err != nil || r.Pending != "" || !json.Valid([]byte(arg)) {
			return "", false
		}
		p.clear()
		return "", p.save(playerRecord{Profile: arg}) == nil
	}
	if method == "status" && p.session != nil {
		data, _ := json.Marshal(p.session)
		return string(data), true
	}
	r, err := p.read()
	if err != nil {
		return "", false
	}
	switch method {
	case "mode":
		if r.Pending != "" && r.Enrollment != "" {
			return "desktop", true
		}
		if r.Profile == "" && p.host != nil && bundledAddress != "" {
			if _, err := os.Stat(filepath.Join(p.host.Engine.Dir, "binding.json")); errors.Is(err, os.ErrNotExist) {
				return "desktop", true
			}
		}
		return "player", true
	case "read":
		if r.Pending != "" {
			p.session = &movehost.PairInfo{State: "review", Fingerprint: r.Pending}
			return "", true
		}
		return r.Profile, true
	case "status":
		return "{}", true
	case "start", "start-computer":
		desktop := method == "start-computer"
		if r.Profile != "" || bundledAddress == "" || (desktop && p.host == nil) {
			return "", false
		}
		p.clear()
		p.start(desktop)
		return "", true
	case "confirm":
		if r.Pending == "" || r.Pending != arg {
			return "", false
		}
		if r.Enrollment != "" {
			if p.host == nil || p.host.ReviewDesktop(r.Enrollment, arg, true) != nil {
				return "", false
			}
			r.Enrollment = ""
		}
		r.Pending = ""
		if p.save(r) != nil {
			return "", false
		}
		p.clear()
		return r.Profile, true
	}
	return "", false
}

// Pointers belong to the native Flutter method handler for this call only.
func (p *playerDevice) call(method, arg, output *byte, capacity uintptr) uintptr {
	value, ok := p.handle(windows.BytePtrToString(method), windows.BytePtrToString(arg))
	if !ok || uintptr(len(value)) >= capacity {
		return 0
	}
	n := copy(unsafe.Slice(output, capacity), value)
	return uintptr(n + 1)
}
