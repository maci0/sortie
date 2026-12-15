package backend

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// The follow-up POST lands
// server-side but its reply is dropped. Resume re-reads status and, the
// agent reporting Running, adopts the landed follow-up (resumed=true,
// one send) instead of returning the RPC error, after which a poll could
// send a duplicate. A genuine send failure (status still Finished) still
// errors and allows a retry send.
func TestGrokResumeLostResponseAdoptsOnce(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	var followups atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "AddAsyncFollowupBackgroundComposer") {
			// First send: record the follow-up, then 503.
			if followups.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				fmt.Fprint(w, `{"error":"lost"}`)
				return
			}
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

	s := &session.Session{ID: "20261208-120100", Agent: "bc-1"}
	resumed, err := (grok{}).Resume(context.Background(), s)
	if err != nil || !resumed {
		t.Fatalf("lost-response Resume = %v, %v; want true, nil (adopt landed follow-up)", resumed, err)
	}
	if got := followups.Load(); got != 1 {
		t.Fatalf("follow-ups = %d, want 1 (no duplicate send after reconcile)", got)
	}
	// Sequential rerun stays a no-op: status is RUNNING now.
	if got, err := (grok{}).Resume(context.Background(), s); err != nil || got {
		t.Errorf("rerun Resume = %v, %v; want false, nil", got, err)
	}
	if got := followups.Load(); got != 1 {
		t.Errorf("follow-ups after rerun = %d, want 1", got)
	}
}

// A send that never landed (status
// still Finished on the reconcile read) keeps the error, so the caller
// warns and a later poll retries the send.
func TestGrokResumeSendFailureStillErrors(t *testing.T) {
	for _, status := range []string{"FINISHED", "ERROR", "ARCHIVED"} {
		t.Run(status, func(t *testing.T) {
			t.Setenv("XDG_CACHE_HOME", t.TempDir())
			var followups atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "AddAsyncFollowupBackgroundComposer") {
					followups.Add(1)
					http.Error(w, "down", http.StatusServiceUnavailable)
					return
				}
				current := "FINISHED"
				if followups.Load() != 0 {
					current = status
				}
				fmt.Fprintf(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_%s"}}}`, current)
			}))
			defer srv.Close()
			stubRPC(t, srv)
			s := &session.Session{ID: "20261208-120200", Agent: "bc-1"}
			resumed, err := (grok{}).Resume(t.Context(), s)
			if err == nil || resumed || followups.Load() != 1 {
				t.Fatalf("failed-send Resume = %v, %v, POSTs = %d", resumed, err, followups.Load())
			}
		})
	}
}
