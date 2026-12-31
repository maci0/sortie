package backend

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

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
			err := (grok{}).RenewGitLogin(t.Context(), &session.Session{ID: "20261231-120000", Agent: "bc-1"})
			if tc.err == "" && (err != nil || followups.Load() != 1) || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err) || followups.Load() != 0) {
				t.Errorf("RenewGitLogin = %v after %d follow-ups, want %q", err, followups.Load(), tc.err)
			}
		})
	}
	if err := (grok{}).RenewGitLogin(t.Context(), &session.Session{Backend: "grok"}); err == nil {
		t.Error("a session without an agent: no error")
	}
}
