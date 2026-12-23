package backend

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maci0/sortie/internal/deadnet"
	"github.com/maci0/sortie/internal/session"
)

// A launch that fails because the computer changed networks releases its VM within two minutes. The client
// still has the old network's HTTP/2 connection, which never answers.
func TestGrokReleaseLeavesDeadConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		oldToken, oldClient := rpcToken, rpcHTTPClient
		defer func() { rpcToken, rpcHTTPClient = oldToken, oldClient }()
		rpcToken = func() (string, error) { return "fixture", nil }
		var archived atomic.Bool
		hc, leave := deadnet.Client(t, oldClient, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/aiserver.v1.BackgroundComposerService/ArchiveBackgroundComposer" {
				archived.Store(true)
			}
			fmt.Fprint(w, `{"composer":{"composer":{"status":"BACKGROUND_COMPOSER_STATUS_RUNNING"}}}`)
		})
		rpcHTTPClient = hc
		s := &session.Session{Agent: "bc-1"}
		if st, err := (grok{}).StatusErr(t.Context(), s); err != nil || st != Running {
			t.Fatalf("StatusErr = %v, %v", st, err)
		}
		leave()
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		if err := (grok{}).Release(ctx, s); err != nil || !archived.Load() {
			t.Fatalf("Release = %v, archived %v", err, archived.Load())
		}
	})
}
