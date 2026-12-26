package backend

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// A second Release (rm retried after a crash between Release and session
// removal) must succeed. A second Archive may error server-side, stranding
// the session forever, so Release reads status first and skips archiving a
// stopped/archived agent.
func TestGrokReleaseIdempotent(t *testing.T) {
	var archives atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == rpcEndpointPath("GetBackgroundComposerInfo"):
			fmt.Fprint(w, `{"composer":{"composer":{"status":"COMPOSER_STATUS_ARCHIVED","isArchived":true}}}`)
		case r.URL.Path == rpcEndpointPath("ArchiveBackgroundComposer"):
			// Second archive errors, like a provider rejecting re-archive.
			if archives.Add(1) > 1 {
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"message":"already archived"}`)
				return
			}
			// Models the sequential rerun; the lost-reply case is
			// TestGrokReleaseLostResponse.
			w.WriteHeader(http.StatusOK)
			fmt.Fprint(w, `{}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	stubRPC(t, srv)

	ctx := context.Background()
	s := &session.Session{ID: "1207-150000", Agent: "agent-1"}
	if err := (grok{}).Release(ctx, s); err != nil {
		t.Fatalf("first Release (already archived): %v", err)
	}
	if err := (grok{}).Release(ctx, s); err != nil {
		t.Fatalf("second Release: %v (rerun must converge)", err)
	}
	if got := archives.Load(); got != 0 {
		t.Errorf("Archive called %d times, want 0 (already archived agent needs no archive)", got)
	}
}

// A status read confirms an archive that applied despite a lost reply.
func TestGrokReleaseLostResponse(t *testing.T) {
	var archives atomic.Int32
	var archived atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == rpcEndpointPath("GetBackgroundComposerInfo"):
			if archived.Load() {
				fmt.Fprint(w, `{"composer":{"composer":{"status":"COMPOSER_STATUS_ARCHIVED","isArchived":true}}}`)
			} else {
				fmt.Fprint(w, `{"composer":{"composer":{"status":"COMPOSER_STATUS_RUNNING","isArchived":false}}}`)
			}
		case r.URL.Path == rpcEndpointPath("ArchiveBackgroundComposer"):
			archives.Add(1)
			archived.Store(true)
			// First archive: applied server-side, then a 503 (lost response).
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `{"message":"try again"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	stubRPC(t, srv)

	ctx := context.Background()
	s := &session.Session{ID: "1207-150000", Agent: "agent-1"}
	if err := (grok{}).Release(ctx, s); err != nil {
		t.Fatalf("first Release should confirm the archive: %v", err)
	}
	if err := (grok{}).Release(ctx, s); err != nil {
		t.Fatalf("retry Release after lost response: %v (must adopt the applied archive)", err)
	}
	if got := archives.Load(); got != 1 {
		t.Errorf("Archive calls = %d, want 1 (retry must not re-archive)", got)
	}
}

func TestGrokReleaseMissingOnArchive(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case rpcEndpointPath("GetBackgroundComposerInfo"):
			fmt.Fprint(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_RUNNING"}}}`)
		case rpcEndpointPath("ArchiveBackgroundComposer"):
			http.Error(w, "Background composer not found.", http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	stubRPC(t, srv)

	if err := (grok{}).Release(t.Context(), &session.Session{ID: "1207-150000", Agent: "agent-1"}); err != nil {
		t.Fatalf("Release when agent vanished before Archive = %v, want nil", err)
	}
}

func rpcEndpointPath(method string) string {
	// rpc requests rpcEndpoint+method and rpcEndpoint is srv.URL+"/", so
	// the path is "/"+method.
	return "/" + method
}
