package backend

import (
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maci0/sortie/internal/session"
)

// A waiter breaks a trust lock it has seen unchanged for staleAfter, so work under the lock must
// end before then: Resume's status re-check hanging on the provider must not hold the lock past it,
// or a second Resume breaks in and sends a duplicate follow-up.
func TestResumeBoundsWorkUnderLock(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	synctest.Test(t, func(t *testing.T) {
		oldStale := staleAfter
		staleAfter = 400 * time.Millisecond
		t.Cleanup(func() { staleAfter = oldStale })
		var calls atomic.Int32
		oldToken, oldClient := rpcToken, rpcHTTPClient
		defer func() { rpcToken, rpcHTTPClient = oldToken, oldClient }()
		rpcToken = func() (string, error) { return "tok", nil }
		rpcHTTPClient = &http.Client{Transport: bootTransport(func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/GetBackgroundComposerInfo") && calls.Add(1) == 1 {
				body := `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_FINISHED"}}}`
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			}
			<-r.Context().Done() // the provider hangs
			return nil, r.Context().Err()
		})}

		done := make(chan error, 1)
		start := time.Now()
		go func() {
			_, err := (grok{}).Resume(t.Context(), &session.Session{ID: "20261210-120000", Agent: "bc-1"})
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Error("Resume succeeded against a hung provider; want the recheck's error")
			}
			if d := time.Since(start); d >= staleAfter {
				t.Errorf("Resume held the lock %s; want under staleAfter %s", d, staleAfter)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Resume still holds the lock after 5s")
		}
	})
}
