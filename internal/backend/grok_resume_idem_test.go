package backend

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

// Two concurrent Resume callers (wait and attach polling on independent
// timers, or status beside attach) both read Finished but must send one
// follow-up between them: the per-session lock serializes check-and-send,
// and the loser re-reads status inside it, seeing RUNNING once the
// winner's follow-up lands. A sequential rerun stays a no-op too.
func TestGrokResumeConcurrentSendsOnce(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	var followups atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "AddAsyncFollowupBackgroundComposer") {
			followups.Add(1)
			fmt.Fprint(w, `{}`)
			return
		}
		if followups.Load() > 0 {
			fmt.Fprint(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_RUNNING"}}}`)
			return
		}
		fmt.Fprint(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_FINISHED"}}}`)
	}))
	defer srv.Close()
	stubRPC(t, srv)

	s := &session.Session{ID: "20261208-120000", Agent: "bc-1"}
	var wg sync.WaitGroup
	resumed := make([]bool, 4)
	for i := range resumed {
		wg.Go(func() { resumed[i], _ = (grok{}).Resume(context.Background(), s) })
	}
	wg.Wait()
	if got := followups.Load(); got != 1 {
		t.Errorf("concurrent Resume follow-ups = %d, want 1", got)
	}
	sends := 0
	for _, r := range resumed {
		if r {
			sends++
		}
	}
	if sends != 1 {
		t.Errorf("concurrent Resume claimed %d resumes, want exactly 1", sends)
	}
	if got, err := (grok{}).Resume(context.Background(), s); err != nil || got {
		t.Errorf("sequential Resume after resume = %v, %v; want false, nil", got, err)
	}
	if got := followups.Load(); got != 1 {
		t.Errorf("follow-ups after sequential rerun = %d, want 1", got)
	}
}

// Only the start of a turn makes Grok renew the login, so a running turn, which may be somebody's work, is
// refused. An agent that declined to hold its VM can still renew the login.
func TestGrokRenewGitLogin(t *testing.T) {
	for _, tc := range []struct{ status, err string }{
		{"FINISHED", ""},
		{"RUNNING", "agent bc-1 is running: Grok renews the login only at the start of a turn"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			t.Setenv("XDG_CACHE_HOME", t.TempDir())
			var followups atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "AddAsyncFollowupBackgroundComposer") {
					followups.Add(1)
					body, _ := io.ReadAll(r.Body)
					if !strings.Contains(string(body), gitLoginFollowup) || strings.Contains(string(body), HoldingFile) {
						t.Errorf("follow-up = %s, want one that ends the turn", body)
					}
					fmt.Fprint(w, `{}`)
					return
				}
				fmt.Fprintf(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_%s"}},"conversation":[{"type":"MESSAGE_TYPE_AI","text":"DECLINED"}]}`, tc.status)
			}))
			defer srv.Close()
			stubRPC(t, srv)
			_, err := (grok{}).RenewGitLogin(t.Context(), &session.Session{ID: "20261231-120000", Agent: "bc-1"})
			if tc.err == "" && (err != nil || followups.Load() != 1) || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err) || followups.Load() != 0) {
				t.Errorf("RenewGitLogin = %v after %d follow-ups, want %q", err, followups.Load(), tc.err)
			}
		})
	}
	if _, err := (grok{}).RenewGitLogin(t.Context(), &session.Session{Backend: "grok"}); err == nil {
		t.Error("a session without an agent: no error")
	}
}

// fakeGrokTurns is an agent whose follow-ups start a turn and whose pauses end it.
type fakeGrokTurns struct {
	running      atomic.Bool
	sent, pauses atomic.Int32
}

func (f *fakeGrokTurns) start(t *testing.T) *session.Session {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "AddAsyncFollowupBackgroundComposer"):
			f.sent.Add(1)
			f.running.Store(true)
		case strings.HasSuffix(r.URL.Path, "PauseBackgroundComposer"):
			f.pauses.Add(1)
			f.running.Store(false)
		}
		status := "FINISHED"
		if f.running.Load() {
			status = "RUNNING"
		}
		fmt.Fprintf(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_%s"}}}`, status)
	}))
	t.Cleanup(srv.Close)
	stubRPC(t, srv)
	return &session.Session{ID: "20261231-120000", Agent: "bc-1"}
}

// The renewal's turn can end by itself before the login works. A turn that keepalive or resume has started since
// holds the VM, so ending the renewal must not end it.
func TestGrokRenewGitLoginEndsOnlyItsTurn(t *testing.T) {
	for _, resumed := range []bool{false, true} {
		t.Run(fmt.Sprintf("resumed=%v", resumed), func(t *testing.T) {
			var f fakeGrokTurns
			s := f.start(t)
			end, err := (grok{}).RenewGitLogin(t.Context(), s)
			if err != nil {
				t.Fatal(err)
			}
			want := int32(1)
			if resumed {
				want = 0
				f.running.Store(false)
				if sent, err := (grok{}).Resume(t.Context(), s); err != nil || !sent {
					t.Fatalf("Resume = %v, %v", sent, err)
				}
			}
			if err := end(t.Context()); err != nil || f.pauses.Load() != want || f.running.Load() != resumed {
				t.Errorf("end = %v after %d pauses, turn running: %v; want %d and %v", err, f.pauses.Load(), f.running.Load(), want, resumed)
			}
			// Neither way leaves a marker that a later git-login could take for a renewal.
			f.running.Store(true)
			if _, err := (grok{}).RenewGitLogin(t.Context(), s); err == nil || !strings.Contains(err.Error(), "sortie pause") {
				t.Errorf("RenewGitLogin during a later turn = %v, want the advice to pause", err)
			}
		})
	}
}

// A second git-login must not advise sortie pause, which would cut off the renewal that is under way.
func TestGrokRenewGitLoginOverlap(t *testing.T) {
	var f fakeGrokTurns
	s := f.start(t)
	if _, err := (grok{}).RenewGitLogin(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	refused := func(want string) {
		t.Helper()
		_, err := (grok{}).RenewGitLogin(t.Context(), s)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "sortie pause") != (want == "sortie pause") || f.sent.Load() != 1 {
			t.Errorf("RenewGitLogin = %v after %d follow-ups, want %q", err, f.sent.Load(), want)
		}
	}
	refused("another git-login is renewing")

	marker, err := resumeLockTarget(s)
	if err != nil {
		t.Fatal(err)
	}
	// An interrupted git-login left the marker, and the turn that runs now is somebody's work.
	old := time.Now().Add(-gitLoginTurnMax)
	if err := os.Chtimes(marker, old, old); err != nil {
		t.Fatal(err)
	}
	refused("sortie pause")

	// Another command holds the lock and has not started its turn yet.
	f.running.Store(false)
	oldTimeout := lockTimeout
	lockTimeout = 20 * time.Millisecond
	t.Cleanup(func() { lockTimeout = oldTimeout })
	lock, err := acquireTrustLock(t.Context(), marker)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.release()
	refused("another sortie command is starting a turn")
}
