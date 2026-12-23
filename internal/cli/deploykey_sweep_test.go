package cli

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	_ "unsafe" // go:linkname

	"github.com/maci0/sortie/internal/github"
	"github.com/maci0/sortie/internal/session"
)

// The client has no other way to reach a local server from this package.
//
//go:linkname githubAPIBase github.com/maci0/sortie/internal/github.apiBase
var githubAPIBase string

// refusedKeys serves o/repo to a token that may not list its deploy keys.
func refusedKeys(t *testing.T) (list, repo *atomic.Int32) {
	t.Helper()
	list, repo = &atomic.Int32{}, &atomic.Int32{}
	list.Store(http.StatusNotFound)
	repo.Store(http.StatusOK)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/o/repo":
			w.WriteHeader(int(repo.Load()))
			_, _ = w.Write([]byte("{}"))
		case r.Method == http.MethodGet && r.URL.Path == "/repos/o/repo/keys":
			w.WriteHeader(int(list.Load()))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	old := githubAPIBase
	githubAPIBase = srv.URL
	t.Cleanup(func() { githubAPIBase = old; srv.Close() })
	return list, repo
}

// keySweepApp saves a Gauntlet session with nothing left but its deploy key to clean up.
func keySweepApp(t *testing.T, key int64) (*App, *session.Session, *bytes.Buffer) {
	t.Helper()
	stderr := &bytes.Buffer{}
	a := &App{Store: session.Store{Dir: t.TempDir()}, Out: io.Discard, Err: stderr, Sleep: func(context.Context, time.Duration) error { return nil }}
	s := &session.Session{ID: "1207-120000", Backend: "ssh", Repo: "o/repo", Branch: "main", Dir: t.TempDir(), Workdir: "~/.sortie/1207-120000/repo", DeployKeyID: key}
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	return a, s, stderr
}

func TestRemoveWithoutAccessToDeployKeys(t *testing.T) {
	list, repo := refusedKeys(t)
	for _, tc := range []struct {
		name       string
		key        int64
		list, repo int
		removed    bool
	}{
		{"no key, no admin rights", 0, 404, 200, true},
		{"no key, token without the permission", 0, 403, 200, true},
		{"no key, repository deleted", 0, 404, 404, true},
		{"no key, GitHub down", 0, 503, 503, false},
		{"recorded key, no admin rights", 7, 404, 200, false},
		{"recorded key, GitHub down", 7, 404, 503, false},
		{"recorded key, repository deleted", 7, 404, 404, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, s, stderr := keySweepApp(t, tc.key)
			list.Store(int32(tc.list))
			repo.Store(int32(tc.repo))
			op, _, err := a.lockOperation(s.ID)
			if err != nil {
				t.Fatal(err)
			}
			defer op.unlock()
			err = a.finishCleanup(t.Context(), op, s, github.New("test").WithSleep(a.Sleep), &keySweep{})
			if a.Store.Exists(s.ID) == tc.removed || (err == nil) != tc.removed {
				t.Errorf("cleanup = %v, want removed %t", err, tc.removed)
			}
			if tc.removed && !strings.Contains(stderr.String(), `"sortie `+s.ID+`"`) {
				t.Errorf("a key that may remain is not named: %q", stderr)
			}
		})
	}
}

// A launch without admin rights runs keyless, so its rollback has no key to delete either.
func TestRollbackWithoutAccessToDeployKeys(t *testing.T) {
	list, _ := refusedKeys(t)
	a, s, stderr := keySweepApp(t, 0)
	l := &launch{backend: &releaseSpy{}, gh: github.New("test").WithSleep(a.Sleep), unreached: true}
	op := func() *operationJournal {
		op, _, err := a.lockOperation(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		op.phase = opSetup
		return op
	}
	list.Store(http.StatusServiceUnavailable)
	o := op()
	if err := a.rollback(o, s, l); err == nil || !a.Store.Exists(s.ID) {
		t.Errorf("rollback while GitHub is down = %v, want the session kept", err)
	}
	o.unlock()
	list.Store(http.StatusNotFound)
	o = op()
	defer o.unlock()
	if err := a.rollback(o, s, l); err != nil || a.Store.Exists(s.ID) {
		t.Errorf("rollback = %v, want the session gone", err)
	}
	if !strings.Contains(stderr.String(), `"sortie `+s.ID+`"`) {
		t.Errorf("a key that may remain is not named: %q", stderr)
	}
}
