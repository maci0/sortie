package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	_ "unsafe" // go:linkname

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/github"
	"github.com/maci0/sortie/internal/retry"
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

// A listing that failed has waited through its retries, minutes under a rate limit. rm --all and prune must
// not repeat it for every session of the repository. Each session still gets its own outcome.
func TestFailedKeyListingIsNotRepeated(t *testing.T) {
	const recorded = "1207-120001" // the only session with a recorded key
	broken := []string{"1207-120000", recorded, "1207-120002"}
	const healthy = "1207-120003" // of another repository
	old := prunable
	t.Cleanup(func() { prunable = old })
	prunable = func(context.Context, backend.Backend, *session.Session) (bool, error) { return true, nil }
	for _, tc := range []struct {
		name, header string
		status       int
		requests     int32
		kept         []string
	}{
		{"rate limit", "60", http.StatusTooManyRequests, int32(retry.Network.Attempts), broken},
		{"GitHub down", "", http.StatusServiceUnavailable, int32(retry.Network.Attempts), broken},
		{"no admin rights", "", http.StatusNotFound, 1, []string{recorded}},
	} {
		for _, args := range [][]string{{"rm", "--all"}, {"prune", "--yes"}} {
			t.Run(tc.name+"/"+args[0], func(t *testing.T) {
				noGhStub(t)
				t.Setenv("GH_TOKEN", "test")
				var lists, others atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/repos/o/repo/keys":
						lists.Add(1)
						if tc.header != "" {
							w.Header().Set("Retry-After", tc.header)
						}
						w.WriteHeader(tc.status)
					case "/repos/o/other/keys":
						others.Add(1)
						_, _ = w.Write([]byte("[]"))
					default: // the repository itself is visible
						_, _ = w.Write([]byte("{}"))
					}
				}))
				defer srv.Close()
				base := githubAPIBase
				githubAPIBase = srv.URL
				defer func() { githubAPIBase = base }()
				var stderr bytes.Buffer
				a := &App{Store: session.Store{Dir: t.TempDir()}, Out: io.Discard, Err: &stderr}
				fakeSleep(t, a, func(ctx context.Context, _ time.Duration) error { return ctx.Err() })
				for _, id := range append([]string{healthy}, broken...) {
					s := &session.Session{ID: id, Backend: "provider", Provider: "lab", Repo: "o/repo", Branch: "main", Dir: t.TempDir(), Workdir: "~/.sortie/" + id + "/repo"}
					switch id {
					case recorded:
						s.DeployKeyID = 7
					case healthy:
						s.Repo, s.Workdir = "o/other", "~/.sortie/"+id+"/other"
					}
					if err := a.Store.SaveNew(s); err != nil {
						t.Fatal(err)
					}
				}
				err := a.dispatch(t.Context(), args)
				if err == nil {
					t.Fatal("no error for a key that could not be checked")
				}
				if n := lists.Load(); n != tc.requests {
					t.Errorf("%d requests to list the keys, want the %d of one listing", n, tc.requests)
				}
				if n := others.Load(); n != 1 || a.Store.Exists(healthy) {
					t.Errorf("other repository listed %d times, session kept %t", n, a.Store.Exists(healthy))
				}
				for _, id := range broken {
					kept := slices.Contains(tc.kept, id)
					if a.Store.Exists(id) != kept {
						t.Errorf("session %s kept %t, want %t", id, !kept, kept)
					}
					cause := fmt.Sprintf("session %s: deploy key sweep: GitHub GET /repos/o/repo/keys?per_page=100&page=1: %d %s", id, tc.status, http.StatusText(tc.status))
					if strings.Contains(err.Error(), cause) != kept {
						t.Errorf("error = %v, want %q %t", err, cause, kept)
					}
					if strings.Contains(stderr.String(), `"sortie `+id+`"`) == kept {
						t.Errorf("a key that may remain for %s: stderr %q", id, &stderr)
					}
				}
			})
		}
	}
}

// An interrupt during a listing says nothing about the repository.
func TestInterruptedKeyListingIsNotRemembered(t *testing.T) {
	list, _ := refusedKeys(t)
	list.Store(http.StatusServiceUnavailable)
	ctx, cancel := context.WithCancel(t.Context())
	gh := github.New("test").WithSleep(func(ctx context.Context, _ time.Duration) error {
		cancel()
		return ctx.Err()
	})
	keys := &keySweep{}
	if _, err := keys.titleIDs(ctx, gh, "o/repo", "x"); !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted listing = %v", err)
	}
	list.Store(http.StatusNotFound)
	if _, err := keys.titleIDs(t.Context(), gh, "o/repo", "x"); err == nil || errors.Is(err, context.Canceled) {
		t.Errorf("next listing = %v, want GitHub's answer", err)
	}
}
