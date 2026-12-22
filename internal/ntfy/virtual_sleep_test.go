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

// TestWaitAddressVirtualSleep proves poll waits go through Client.Sleep: a 1h
// PollEvery with a recording fake completes instantly and records the wait.
// The 2h timeout exceeds the 1h wait because a wait past the timeout stops
// before the next poll.
func TestWaitAddressVirtualSleep(t *testing.T) {
	t.Parallel()
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if polls.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		fmt.Fprintf(w, `{"event":"message","message":"tailcat=%s"}`, addr)
	}))
	defer srv.Close()
	var waits []time.Duration
	c := &Client{Base: srv.URL + "/", HTTP: srv.Client(), PollEvery: time.Hour,
		Sleep: func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }}
	got, err := c.WaitAddress(context.Background(), "topic", 2*time.Hour, func() error { return nil })
	if err != nil || got != addr {
		t.Fatalf("WaitAddress = %q, %v", got, err)
	}
	if len(waits) != 1 || waits[0] != time.Hour {
		t.Errorf("waits = %v, want [1h0m0s]", waits)
	}
}

// With PollMax set, a long wait polls less often, and never slower than PollMax.
func TestWaitWithSlowsLongWait(t *testing.T) {
	t.Parallel()
	var waits []time.Duration
	c := &Client{PollEvery: 5 * time.Second, PollMax: 30 * time.Second,
		Sleep: func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }}
	empty := func(context.Context) (string, error) { return "", nil }
	if _, err := c.WaitWith(t.Context(), empty, 30*time.Minute, func() error { return nil }); err == nil {
		t.Fatal("no timeout")
	}
	if waits[0] != 5*time.Second || waits[len(waits)-1] != 30*time.Second || len(waits) > 100 {
		t.Errorf("%d waits from %s to %s", len(waits), waits[0], waits[len(waits)-1])
	}
	for i := 1; i < len(waits); i++ {
		if waits[i] < waits[i-1] {
			t.Fatalf("wait %d shrank from %s to %s", i, waits[i-1], waits[i])
		}
	}
}
