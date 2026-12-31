package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int) {
	reply(w, status, map[string]string{"error": http.StatusText(status)})
}

func dbError(w http.ResponseWriter, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, 404)
	} else {
		fail(w, 500)
	}
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	path := r.URL.Path
	switch {
	case servePage(w, r):
		return
	case path == "/health" && r.Method == "GET":
		root, err := s.root()
		available := false
		if err == nil {
			available, _ = s.sharedAvailable(root)
			root.Close()
		}
		reply(w, 200, map[string]any{"status": "ok", "media_available": available})
	case (strings.HasPrefix(path, "/hls/") || strings.HasPrefix(path, "/sub/")) && (r.Method == "GET" || r.Method == "HEAD"):
		if s.versions != nil && r.Method == "GET" {
			s.streams.Add(1)
			defer func() { s.lastPlay.Store(time.Now().Unix()); s.streams.Add(-1) }()
		}
		s.compatible(w, r)
	case strings.HasPrefix(path, "/play/") && r.Method == "GET":
		s.plan(w, r, strings.TrimPrefix(path, "/play/"))
	case path == "/folders" && r.Method == "GET":
		s.folders(w, r)
	case strings.HasPrefix(path, "/stream/") && (r.Method == "GET" || r.Method == "HEAD"):
		s.stream(w, r, strings.TrimPrefix(path, "/stream/"))
	case strings.HasPrefix(path, "/progress/") && (r.Method == "GET" || r.Method == "PUT"):
		s.progress(w, r, strings.TrimPrefix(path, "/progress/"))
	case path == "/continue" && r.Method == "GET":
		list, err := s.recent()
		if err != nil {
			dbError(w, err)
			return
		}
		reply(w, 200, map[string]any{"items": list})
	default:
		fail(w, 404)
	}
}

func mediaError(w http.ResponseWriter, err error) {
	if driveError(err) {
		fail(w, http.StatusServiceUnavailable)
		return
	}
	fail(w, http.StatusNotFound)
}

func (s *server) folders(w http.ResponseWriter, r *http.Request) {
	var path string
	if r.URL.RawQuery != "" {
		q := r.URL.Query()
		if len(q) != 1 || len(q["id"]) != 1 {
			fail(w, 400)
			return
		}
		v, err := s.lookup(q.Get("id"), "folder")
		if err != nil {
			dbError(w, err)
			return
		}
		path = v.path
	}
	root, err := s.root()
	if err != nil {
		fail(w, 503)
		return
	}
	defer root.Close()
	var list []item
	if path == "" {
		list, err = s.selected.Load().listing(root)
	} else {
		list, err = s.selected.Load().readFolder(root, path)
	}
	if err != nil {
		if r.URL.RawQuery == "" {
			fail(w, 503)
			return
		}
		mediaError(w, err)
		return
	}
	if err = s.index(list); err != nil {
		dbError(w, err)
		return
	}
	reply(w, 200, map[string]any{"items": list})
}

// ServeContent 的错误默认是纯文本。保留 Content-Range，统一为 API 的 JSON 错误。
type streamWriter struct {
	http.ResponseWriter
	failed bool
}

func (w *streamWriter) WriteHeader(status int) {
	if status >= 400 {
		w.failed = true
		w.Header().Del("Content-Length")
		fail(w.ResponseWriter, status)
		return
	}
	w.ResponseWriter.WriteHeader(status)
}
func (w *streamWriter) Write(b []byte) (int, error) {
	if w.failed {
		return len(b), nil
	}
	return w.ResponseWriter.Write(b)
}

func (s *server) openVideo(w http.ResponseWriter, id string) (*os.File, item) {
	v, err := s.lookup(id, "video")
	if err != nil {
		dbError(w, err)
		return nil, v
	}
	root, err := s.root()
	if err != nil {
		fail(w, 503)
		return nil, v
	}
	defer root.Close()
	f, actual, err := inspectVideo(root, v.path)
	if err != nil {
		mediaError(w, err)
		return nil, v
	}
	if s.selected.Load().whole && !onMediaVolume(root, f) {
		f.Close()
		fail(w, 404)
		return nil, v
	}
	if actual.Size != v.Size || actual.mtime != v.mtime || actual.key != v.key {
		f.Close()
		fail(w, 404)
		return nil, v
	}
	return f, v
}

func (s *server) playing() bool {
	return s.streams.Load() > 0 || time.Now().Unix()-s.lastPlay.Load() < 5
}

func (s *server) stream(w http.ResponseWriter, r *http.Request, id string) {
	f, v := s.openVideo(w, id)
	if f == nil {
		return
	}
	defer f.Close()
	copyFile, ok := s.versions.variant(v, w, r)
	if !ok {
		return
	}
	s.streams.Add(1)
	defer func() { s.lastPlay.Store(time.Now().Unix()); s.streams.Add(-1) }()
	if copyFile != nil {
		defer copyFile.Close()
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("ETag", `"`+r.URL.Query().Get("variant")+`"`)
		http.ServeContent(&streamWriter{ResponseWriter: w}, r, "video.mp4", time.Time{}, copyFile)
		return
	}
	w.Header().Set("Content-Type", mediaType(v.Name))
	// The library issues a fresh ID when file identity, mtime or size changes.
	w.Header().Set("ETag", `"`+v.ID+`"`)
	http.ServeContent(&streamWriter{ResponseWriter: w}, r, v.Name, time.Unix(0, v.mtime), f)
}

func (s *server) progress(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method == "PUT" && s.versions != nil {
		s.lastPlay.Store(time.Now().Unix())
	}
	var u *update
	if r.Method == "PUT" {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		u = &update{}
		if dec.Decode(u) != nil || !u.valid() || dec.Decode(new(any)) != io.EOF {
			fail(w, 400)
			return
		}
	}
	p, err := s.playback(id, u)
	if errors.Is(err, errConflict) {
		reply(w, 409, map[string]any{"error": errConflict.Error(), "current": p})
	} else if err != nil {
		dbError(w, err)
	} else {
		reply(w, 200, p)
	}
}
