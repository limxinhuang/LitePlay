package main

import (
	"net/http"
	"slices"
)

type encodeRequest struct {
	Action string       `json:"action"`
	Config encodeConfig `json:"config"`
	Key    string       `json:"key"`
}

func (q *renditions) admin(w http.ResponseWriter, r *http.Request, req *encodeRequest) {
	if q == nil {
		fail(w, 503)
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if r.Method == "POST" {
		if req == nil {
			fail(w, 400)
			return
		}
		old := q.Config
		switch req.Action {
		case "save":
			if !req.Config.valid() {
				fail(w, 400)
				return
			}
			if q.active != "" && req.Config.Enabled && (req.Config.Height != old.Height || req.Config.Kbps != old.Kbps || req.Config.Limit != old.Limit || req.Config.Reserve != old.Reserve) {
				fail(w, 409)
				return
			}
			q.Config = req.Config
			if q.Config.Kbps != old.Kbps || q.Config.Height != old.Height {
				for _, j := range q.Jobs {
					if j.State == "skipped" {
						j.State = "queued"
						j.Reason = ""
					}
				}
			}
			q.rescan = true
		case "pause":
			q.Config.Paused = true
		case "resume":
			q.Config.Paused = false
		case "scan":
			q.rescan = true
		case "retry":
			for _, j := range q.Jobs {
				if j.State == "ready" && !j.Disk {
					j.Reason = ""
				}
			}
			for _, j := range q.Jobs {
				if (j.State == "failed" || j.State == "space" || (req.Key != "" && j.State == "removed")) && (req.Key == "" || req.Key == j.Key) {
					j.State = "queued"
					j.Reason = ""
				}
			}
			q.rescan = true
		case "clean":
			if (q.active != "" && (req.Key == "" || req.Key == q.active)) || q.s.playing() {
				fail(w, 409)
				return
			}
			if req.Key == "" {
				q.Config.Enabled = false
				q.Config.Paused = false
			}
			for _, j := range q.Jobs {
				if j.State == "ready" && (req.Key == "" || j.Key == req.Key) {
					if q.remove(j) != nil {
						fail(w, 503)
						return
					}
					j.State = "queued"
					j.Reason = ""
					if req.Key != "" {
						j.State = "removed"
						j.Reason = "已手动清理，不自动重新生成"
						q.rescan = true
					}
				}
			}
		default:
			fail(w, 400)
			return
		}
		if q.save() != nil {
			q.Config = old
			fail(w, 503)
			return
		}
		q.notify()
	}
	jobs := make([]*encodeJob, 0, len(q.Jobs))
	counts := map[string]int{}
	order := map[string]int{"checking": 0, "encoding": 0, "ready": 1, "removed": 2, "failed": 3, "space": 4, "queued": 5, "skipped": 6}
	for _, j := range q.Jobs {
		counts[j.State]++
		jobs = append(jobs, j)
	}
	slices.SortFunc(jobs, func(a, b *encodeJob) int {
		if d := order[a.State] - order[b.State]; d != 0 {
			return d
		}
		return natural(a.Name, b.Name)
	})
	rows := make([]encodeJob, 0, min(100, len(jobs)))
	for _, v := range jobs[:min(len(jobs), 100)] {
		rows = append(rows, *v)
	}
	free := q.free()
	result := map[string]any{"writable": free >= 0, "jobs": rows, "counts": counts, "enabledTools": toolsReady(), "config": q.Config, "free": max(int64(0), free), "used": q.used(),
		"busy": q.busy(), "active": q.active, "percent": q.pct, "eta": q.eta, "note": q.note, "total": len(jobs)}
	reply(w, 200, result)
}
