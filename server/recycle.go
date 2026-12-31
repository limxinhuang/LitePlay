package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"liteplay/server/internal/movesink"
)

const recyclePeriod = 7 * 24 * time.Hour

type trashRequest struct {
	Action string `json:"action"`
	Device int64  `json:"device"`
	Token  string `json:"token"`
}
type recycledVideo struct {
	Token   string `json:"token"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Expires int64  `json:"expires"`
}

func (s *server) trashVolume() string { return s.library + ":" + s.volume.expected }
func (s *server) canTrash(id int64) bool {
	var granted bool
	return id > 0 && s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM trash_grants g JOIN devices d ON d.id=g.device
 WHERE g.device=? AND g.volume=? AND d.library=? AND d.revoked_at IS NULL)`, id, s.trashVolume(), s.library).Scan(&granted) == nil && granted
}
func (s *server) refreshCopies() {
	if q := s.versions; q != nil {
		q.mu.Lock()
		q.rescan = true
		q.mu.Unlock()
		q.notify()
	}
}

// Clients submit only the opaque catalog ID. Paths and identities come from
// the read-only library and are verified again under the writable share.
func (a *access) trashVideo(w http.ResponseWriter, r *http.Request, device int64) {
	id := strings.TrimPrefix(r.URL.Path, "/trash/")
	s := a.s
	if r.URL.RawQuery != "" || r.URL.RawPath != "" || !variantID.MatchString(id) || r.Header.Get("Origin") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") == "" {
		fail(w, 403)
		return
	}
	var confirm struct {
		Video string `json:"video"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256))
	dec.DisallowUnknownFields()
	if dec.Decode(&confirm) != nil || dec.Decode(new(any)) != io.EOF || confirm.Video != id {
		fail(w, 400)
		return
	}
	s.trashMu.Lock()
	defer s.trashMu.Unlock()
	if !s.canTrash(device) {
		fail(w, 403)
		return
	}
	if s.vault == nil {
		fail(w, 503)
		return
	}
	f, v := s.openVideo(w, id)
	if f == nil {
		return
	}
	defer f.Close()
	if !s.selected.Load().allows(v.path, false) {
		fail(w, 403)
		return
	}
	token := fmt.Sprintf("%x", randBytes())
	expires := time.Now().Add(recyclePeriod).UnixMilli()
	// Journal first, so even a lost reply cannot orphan the only file.
	_, err := s.db.Exec(`INSERT INTO recycle(token,volume,video,path,size,stamp,filekey,expires) VALUES(?,?,?,?,?,?,?,?)`, token, s.trashVolume(), id, v.path, v.Size, v.mtime, v.key, expires)
	if err != nil {
		fail(w, 500)
		return
	}
	_, _, err = s.vault(movesink.VaultRequest{Op: "trash", Token: token, Path: v.path, Key: v.key, Mtime: v.mtime, Size: v.Size})
	if err != nil {
		if err != errMoveFrame {
			_, _ = s.db.Exec("DELETE FROM recycle WHERE token=?", token)
		}
		fail(w, 423)
		return
	}
	s.refreshCopies()
	reply(w, 200, map[string]any{"expires": expires})
}

func (s *server) finishTrash(token string, restore bool, now time.Time) error {
	if s.vault == nil || !variantID.MatchString(token) {
		return errMoveFrame
	}
	req := movesink.VaultRequest{Token: token, Op: "purge"}
	var expires int64
	if err := s.db.QueryRow("SELECT path,size,stamp,filekey,expires FROM recycle WHERE token=? AND volume=?", token, s.trashVolume()).Scan(&req.Path, &req.Size, &req.Mtime, &req.Key, &expires); err != nil {
		return err
	}
	if restore {
		req.Op = "restore"
		if !s.selected.Load().allows(req.Path, false) {
			return errMoveFrame
		}
	} else if expires > now.UnixMilli() {
		return errMoveFrame
	}
	if _, _, err := s.vault(req); err != nil {
		return err
	}
	_, err := s.db.Exec("DELETE FROM recycle WHERE token=? AND volume=?", token, s.trashVolume())
	return err
}
func (s *server) sweepTrash(ctx context.Context, now time.Time) {
	rows, err := s.db.QueryContext(ctx, "SELECT token FROM recycle WHERE volume=? AND expires<=? ORDER BY expires", s.trashVolume(), now.UnixMilli())
	if err != nil {
		return
	}
	var expired []string
	for rows.Next() {
		var token string
		if rows.Scan(&token) == nil {
			expired = append(expired, token)
		}
	}
	rows.Close()
	for _, token := range expired {
		if ctx.Err() != nil {
			return
		}
		s.trashMu.Lock()
		_ = s.finishTrash(token, false, now)
		s.trashMu.Unlock()
	}
}
func (s *server) recycleLoop(ctx context.Context) {
	t := time.NewTicker(15 * time.Minute)
	defer t.Stop()
	for {
		s.sweepTrash(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
func (a *access) recycleAdmin(w http.ResponseWriter, r *http.Request, q *trashRequest) {
	s := a.s
	available := false
	if s.vault != nil {
		_, _, err := s.vault(movesink.VaultRequest{Op: "space"})
		available = err == nil
	}
	if r.Method == "POST" {
		if q == nil {
			fail(w, 400)
			return
		}
		s.trashMu.Lock()
		defer s.trashMu.Unlock()
		switch q.Action {
		case "grant", "deny":
			var err error
			if q.Action == "grant" {
				if !available {
					fail(w, 503)
					return
				}
				_, err = s.db.Exec(`INSERT OR IGNORE INTO trash_grants(device,volume) SELECT id,? FROM devices WHERE id=? AND library=? AND revoked_at IS NULL`, s.trashVolume(), q.Device, s.library)
				if err == nil && !s.canTrash(q.Device) {
					fail(w, 404)
					return
				}
			} else {
				_, err = s.db.Exec("DELETE FROM trash_grants WHERE device=? AND volume=?", q.Device, s.trashVolume())
			}
			if err != nil {
				fail(w, 500)
				return
			}
		case "restore":
			if err := s.finishTrash(q.Token, true, time.Now()); err != nil {
				fail(w, 409)
				return
			}
			s.refreshCopies()
		default:
			fail(w, 400)
			return
		}
	}
	devices, e := a.devices()
	if e != nil {
		fail(w, 500)
		return
	}
	grants := map[int64]bool{}
	for _, d := range devices {
		grants[d.ID] = s.canTrash(d.ID)
	}
	rows, err := s.db.Query("SELECT token,path,size,expires FROM recycle WHERE volume=? ORDER BY expires", s.trashVolume())
	if err != nil {
		fail(w, 500)
		return
	}
	defer rows.Close()
	list := []recycledVideo{}
	for rows.Next() {
		var v recycledVideo
		if rows.Scan(&v.Token, &v.Name, &v.Size, &v.Expires) != nil {
			fail(w, 500)
			return
		}
		v.Name = filepath.Base(v.Name)
		list = append(list, v)
	}
	reply(w, 200, map[string]any{"available": available, "items": list, "devices": devices, "grants": grants})
}
