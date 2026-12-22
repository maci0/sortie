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

// TestClientVirtualSleepPinsRetryWaits proves WithSleep reaches every
// retry.Do in the client (api, download, downloadTo): a 429 then 200 with
// a 1h policy Base completes instantly on the recording fake, which
// records exactly that Base; a host-clock sleep would burn the hour (ctx
// bounds it).
func TestClientVirtualSleepPinsRetryWaits(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"message":"slow down"}`)
			return
		}
		fmt.Fprint(w, `{"tag_name":"v1"}`)
	}))
	defer srv.Close()
	c := testClient(t, srv.Config.Handler)
	c.retryPolicy = &retry.Policy{Attempts: 2, Base: time.Hour}
	var waits []time.Duration
	c.WithSleep(func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil })
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	start := time.Now()
	rel, err := c.LatestRelease(ctx, "o/r")
	if err != nil || rel.Tag != "v1" {
		t.Fatalf("LatestRelease = %q, %v; want v1 after one 429 (virtual sleep)", rel.Tag, err)
	}
	if hits.Load() != 2 {
		t.Errorf("hits = %d, want 2", hits.Load())
	}
	if len(waits) != 1 || waits[0] != time.Hour {
		t.Errorf("waits = %v, want [1h0m0s] through WithSleep", waits)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("retry burned %v real time; WithSleep must step virtual time", d)
	}
	// Nil sleep keeps the real timer (production wiring).
	if got := New("tok").WithSleep(nil); got.sleep != nil {
		t.Error("WithSleep(nil) must leave sleep nil (real timer)")
	}
}
