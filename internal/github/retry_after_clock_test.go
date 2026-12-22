package github

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/retry"
)

// TestAPIHonorsRetryAfterDateViaInjectedClock pins the deterministic seam:
// an HTTP-date Retry-After parses against Client.now (wired from
// cli.App.Now), not the host clock. Injected is real-now+2h and the hint
// injected+1s: a host-clock parse would wait ~2h, the injected one ~1s.
// The 15s ctx bounds a failing run.
func TestAPIHonorsRetryAfterDateViaInjectedClock(t *testing.T) {
	var hits atomic.Int32
	injected := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)
	hint := injected.Add(time.Second).Format(http.TimeFormat)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.Header().Set("Retry-After", hint)
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"message":"slow down"}`)
			return
		}
		fmt.Fprint(w, `{"tag_name":"v1"}`)
	}))
	defer srv.Close()
	c := testClient(t, srv.Config.Handler)
	c.retryPolicy = &retry.Policy{Attempts: 2, Base: time.Millisecond}
	c.now = func() time.Time { return injected }
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	start := time.Now()
	rel, err := c.LatestRelease(ctx, "o/r")
	if err != nil || rel.Tag != "v1" {
		t.Fatalf("LatestRelease = %q, %v; want v1 after one date-form 429 (injected clock)", rel.Tag, err)
	}
	if hits.Load() != 2 {
		t.Errorf("hits = %d, want 2", hits.Load())
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("retry waited %v; date hint must derive from injected clock (~1s), not host clock (~2h)", d)
	}
}
