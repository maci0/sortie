package ntfy

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// TestWaitAddressRetryAfterDateUsesInjectedClock pins the HTTP-date form:
// like github/grok, ntfy must parse Retry-After against its injected clock,
// so a date hint 2s past the injected instant waits 2s even when the host
// wall clock is hours away (a simulated run's seeded instant).
func TestWaitAddressRetryAfterDateUsesInjectedClock(t *testing.T) {
	t.Parallel()
	injected := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	hint := injected.Add(2 * time.Second).Format(http.TimeFormat)
	var waits []time.Duration
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			w.Header().Set("Retry-After", hint)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintf(w, "{\"message\":\"tailcat=%s\"}", addr)
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL + "/", HTTP: srv.Client(), PollEvery: time.Second,
		Sleep: func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil },
		Now:   func() time.Time { return injected }}
	got, err := c.WaitAddress(context.Background(), "topic", time.Minute, func() error { return nil })
	if err != nil || got != addr {
		t.Fatalf("WaitAddress = %q, %v; want %q", got, err, addr)
	}
	if len(waits) != 1 || waits[0] != 2*time.Second {
		t.Errorf("waits = %v, want [2s] (HTTP-date against injected clock)", waits)
	}
}
