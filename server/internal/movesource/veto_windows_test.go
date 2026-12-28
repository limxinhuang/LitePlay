package movesource

import (
	"context"
	"net/http"
	"os"
	"testing"
)

type auditHook func(*http.Request) (*http.Response, error)

func (h auditHook) RoundTrip(r *http.Request) (*http.Response, error) { return h(r) }
func TestAuditVeto(t *testing.T) {
	for _, stage := range []string{"receipt", "cleanup-check", "before-delete"} {
		for _, mode := range []string{"keep", "cancel"} {
			t.Run(stage+"/"+mode, func(t *testing.T) {
				fake := newCleanupFake()
				e := newCleanupEngine(t, fake)
				task := makeMoveTask(t, e, fake, t.TempDir(), []int64{9, 10}, 20000)
				orig := e.Client.Transport
				if orig == nil {
					orig = http.DefaultTransport
				}
				hit := false
				veto := func() {
					if hit {
						return
					}
					hit = true
					if mode == "keep" {
						rep, err := e.KeepCleanup(task.BatchID)
						if err != nil {
							t.Fatal(err)
						}
						t.Log("keep acknowledged:", rep.State, rep.Retained)
					} else if err := e.CancelCleanup(task.BatchID); err != nil {
						t.Fatal(err)
					} else {
						t.Log("cancel acknowledged")
					}
				}
				if stage == "before-delete" {
					faultDelete = func(string) error { veto(); return nil }
					t.Cleanup(func() { faultDelete = nil })
				}
				e.Client.Transport = auditHook(func(r *http.Request) (*http.Response, error) {
					if r.URL.Path == "/move/v1/"+stage {
						veto()
					}
					return orig.RoundTrip(r)
				})
				rep, err := e.RunCleanup(context.Background(), task, runCleanupOpts())
				if !hit {
					t.Fatal("not reached", err)
				}
				if rep != nil {
					t.Log("report:", rep.State, rep.Deleted, rep.Retained)
				}
				again, err := New(e.Dir)
				if err != nil {
					t.Fatal(err)
				}
				again.Client, again.Base = e.Client, e.Base
				if _, err := again.RunCleanup(context.Background(), task, runCleanupOpts()); err == nil {
					t.Error("清理否决在重启后失效")
				}
				for i, f := range task.Files {
					if _, err := os.Stat(f.Path); os.IsNotExist(err) {
						t.Errorf("synthetic source %d missing", i)
					} else if err != nil {
						t.Fatal(err)
					}
				}
			})
		}
	}
}
