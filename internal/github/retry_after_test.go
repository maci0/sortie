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

// A 429 carrying Retry-After must space the retry by at least that hint,
// not the smaller fixed backoff: re-hitting before the server's stated
// time earns another 429. The hint is 1s and the policy Base 1ms, so only
// the hint explains a >=1s wait: the real second is the assertion, not
// burned backoff.
func TestAPIHonorsRetryAfter(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"message":"slow down"}`)
			return
		}
		fmt.Fprint(w, `{"tag_name":"v1"}`)
	}))
	defer srv.Close()
	c := testClient(t, srv.Config.Handler)
	c.retryPolicy = &retry.Policy{Attempts: 2, Base: time.Millisecond, Max: 30 * time.Second}
	start := time.Now()
	rel, err := c.LatestRelease(context.Background(), "o/r")
	if err != nil || rel.Tag != "v1" {
		t.Fatalf("LatestRelease = %q, %v; want v1 after one 429", rel.Tag, err)
	}
	if hits.Load() != 2 {
		t.Errorf("hits = %d, want 2 (429 then 200)", hits.Load())
	}
	if d := time.Since(start); d < time.Second {
		t.Errorf("retry waited %v, want at least the 1s Retry-After hint", d)
	}
}
