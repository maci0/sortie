package ntfy

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// A hostile or mis-clocked Retry-After at the duration ceiling (delta at
// maxDuration, or a far-future HTTP-date) must not park WaitAddress past
// its own timeout: the hint stretches one wait to at most the budget, so the
// loop times out at `timeout` instead of sleeping the hint (real mode: blind
// until the ctx deadline; virtual mode: budget blown in one step). The fake
// sleep records the wait and returns nil at once, off the real clock.
func TestWaitAddressCapsRetryAfterAtTimeout(t *testing.T) {
	t.Parallel()
	for _, hint := range []string{"9223372036854775807", "3600"} {
		var waits []time.Duration
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", hint)
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		c := &Client{Base: srv.URL + "/", HTTP: srv.Client(), PollEvery: time.Second,
			Sleep: func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }}
		// timeout well below both hints (1h, ~292y): a single wait must be
		// capped at it, and the next loop top ends the wait.
		_, err := c.WaitAddress(context.Background(), "topic", 30*time.Second, func() error { return nil })
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), "429") {
			t.Fatalf("hint %s: err = %v, want timeout naming last poll error 429", hint, err)
		}
		if len(waits) == 0 || waits[0] > 30*time.Second {
			t.Errorf("hint %s: first wait = %v, want <= timeout 30s (waits %v)", hint, waits, waits)
		}
	}
}

// A server asking for an hour must not hide an address posted meanwhile, or an agent that ended,
// until the launch has timed out.
func TestWaitAddressPollsAgainDespiteLongRetryAfter(t *testing.T) {
	t.Parallel()
	ended := errors.New("agent ended")
	for name, tc := range map[string]struct {
		posted bool
		alive  func(checks int) error
		want   error
	}{
		"address posted": {posted: true, alive: func(int) error { return nil }},
		"agent ended": {want: ended, alive: func(checks int) error {
			if checks > 1 {
				return ended
			}
			return nil
		}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				polls, checks := 0, 0
				c := &Client{Base: "https://ntfy.invalid/", HTTP: &http.Client{Transport: inMemory(func(w http.ResponseWriter, _ *http.Request) {
					if polls++; polls == 1 || !tc.posted {
						w.Header().Set("Retry-After", "3600")
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					fmt.Fprintf(w, `{"message":"tailcat=%s"}`, addr)
				})}}
				start := time.Now()
				got, err := c.WaitAddress(t.Context(), "t", 30*time.Minute, func() error { checks++; return tc.alive(checks) })
				if !errors.Is(err, tc.want) || tc.posted != (got == addr) {
					t.Errorf("WaitAddress = %q, %v; want posted %v, error %v", got, err, tc.posted, tc.want)
				}
				if d := time.Since(start); d > 5*time.Minute {
					t.Errorf("noticed after %s", d)
				}
			})
		})
	}
}
