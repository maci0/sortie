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

// With an unreadable (Unknown) status, grok Release must NOT archive:
// archiving blind and reporting success forgets a maybe-live agent; failing
// closed keeps the session for an rm retry.
func TestGrokReleaseUnknownDoesNotArchive(t *testing.T) {
	var archives atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == rpcEndpointPath("GetBackgroundComposerInfo"):
			w.WriteHeader(http.StatusBadRequest) // permanent read failure -> Unknown
			fmt.Fprint(w, `{"message":"gone"}`)
		case r.URL.Path == rpcEndpointPath("ArchiveBackgroundComposer"):
			archives.Add(1)
			w.WriteHeader(http.StatusOK)
			fmt.Fprint(w, `{}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	stubRPC(t, srv)

	err := grok{}.Release(context.Background(), &session.Session{Agent: "a"})
	if archives.Load() != 0 {
		t.Fatalf("Release archived blind on Unknown status (archives=%d)", archives.Load())
	}
	if err == nil {
		t.Fatal("Release on Unknown returned nil; want a surfaced error keeping the session")
	}
}
