package backend

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// The status re-read under the resume lock must propagate its error like
// the first check, not fold into (false, nil), a silent "not finished":
// an unreadable status is a failure the caller warns on. First check says
// Finished, the recheck fails with a permanent 400 (a 503 would burn the
// read-only retry backoff).
func TestGrokResumeRecheckErrorPropagates(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	var statusCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "GetBackgroundComposerInfo") {
			if statusCalls.Add(1) == 1 {
				fmt.Fprint(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_FINISHED"}}}`)
				return
			}
			http.Error(w, `{"code":"invalid"}`, http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, `{"runId":"run-1"}`)
	}))
	defer srv.Close()
	stubRPC(t, srv)
	got, err := (grok{}).Resume(context.Background(), &session.Session{Agent: "bc-1"})
	if got || err == nil {
		t.Fatalf("Resume = %v, %v; want false with the recheck cause", got, err)
	}
	if !strings.Contains(err.Error(), "bc-1") {
		t.Fatalf("Resume error %q does not name the agent", err)
	}
}

// A lock file that cannot be created stops every later resume too, so Resume must say so. Reported
// as "nothing to resume", keepalive stays silent while Grok recycles the VM.
func TestGrokResumeReportsUnusableLock(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	calls := fakeGrokRPC(t, func(string, string) string {
		return `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_FINISHED"}}}`
	})
	s := &session.Session{ID: "20261208-120300", Agent: "bc-1"}
	target, err := resumeLockTarget(s)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(target)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if f, err := os.Create(filepath.Join(dir, "probe")); err == nil {
		_ = f.Close()
		t.Skip("directory permissions do not bind this user or platform")
	}
	if resumed, err := (grok{}).Resume(t.Context(), s); resumed || err == nil {
		t.Fatalf("Resume = %v, %v, want the lock error", resumed, err)
	}
	for _, c := range *calls {
		if strings.HasPrefix(c, "AddAsync") {
			t.Error("sent a follow-up without the lock")
		}
	}
}
