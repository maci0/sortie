package ntfy

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A Sleep seam that returns nil past the deadline (virtual time stepping
// past `timeout`) must not spin polls forever: the virtual budget bounds
// the wait even when the injected sleep reports success. The fake returns
// instantly (one PollEvery step per poll), so only the virtual budget can
// stop the loop; a real context deadline would spin until the host clock
// fired, then keep polling in real time.
func TestWaitAddressVirtualSleepPastTimeoutReturns(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL + "/", HTTP: srv.Client(), PollEvery: time.Second,
		Sleep: func(_ context.Context, _ time.Duration) error { return nil }}
	start := time.Now()
	_, err := c.WaitAddress(context.Background(), "t", 50*time.Millisecond, func() error { return nil })
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "429") {
		t.Fatalf("err = %v, want timeout naming last poll error 429", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("virtual wait burned %v real time; budget must bound it", d)
	}
}
