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

// The VM posts its address and the agent then ends its turn, both after a poll that saw neither. The
// launch must take the address instead of discarding a working VM.
func TestWaitTakesAddressPostedBeforeTheAgentEnded(t *testing.T) {
	t.Parallel()
	posted := false
	poll := func(context.Context) (string, error) {
		if posted {
			return addr, nil
		}
		return "", nil
	}
	ended := errors.New("agent ended its turn")
	alive := func() error {
		posted = true
		return ended
	}
	c := &Client{PollEvery: time.Millisecond}
	if got, err := c.WaitWith(t.Context(), poll, time.Minute, alive); got != addr || err != nil {
		t.Errorf("WaitWith = %q, %v; want the address", got, err)
	}
	none := func(context.Context) (string, error) { return "", errors.New("poll failed") }
	if _, err := c.WaitWith(t.Context(), none, time.Minute, alive); !errors.Is(err, ended) {
		t.Errorf("err = %v, want the agent's", err)
	}
}
