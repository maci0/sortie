package ntfy

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A permanent poll status (4xx other than 429: bad topic, missing topic,
// unauthenticated custom server), like ErrConflict, cannot resolve by waiting
// out the address timeout. Like the github and grok clients, ntfy treats every
// non-transient status as permanent instead of polling a 404 until the launch
// times out.
func TestWaitAddressPermanentStatusReturnsPromptly(t *testing.T) {
	t.Parallel()
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		polls.Add(1)
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"code":40401,"message":"topic not found"}`)
	}))
	defer srv.Close()
	var waits []time.Duration
	c := &Client{Base: srv.URL + "/", HTTP: srv.Client(), PollEvery: time.Second,
		Sleep: func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }}
	_, err := c.WaitAddress(context.Background(), "topic", time.Minute, func() error { return nil })
	if err == nil || !strings.Contains(err.Error(), "404") || strings.Contains(err.Error(), "no tailcat address") {
		t.Fatalf("WaitAddress on permanent 404 = %v, want the 404 poll error at once", err)
	}
	var se *pollStatusError
	if !errors.As(err, &se) || se.Code != http.StatusNotFound {
		t.Errorf("err = %v (%T), want pollStatusError code 404", err, err)
	}
	if polls.Load() != 1 || len(waits) != 0 {
		t.Errorf("polls = %d, waits = %v, want one poll and no wait", polls.Load(), waits)
	}
}

// Retry-After rides on every transient status, like the github and grok
// clients (429 or any 5xx), not only 429/503: a 500 from a restarted
// ntfy server may ask for a longer pause than PollEvery.
func TestPollRetryAfterOn500(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "3")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL + "/", HTTP: http.DefaultClient}
	_, err := c.poll(context.Background(), "t")
	var se *pollStatusError
	if !errors.As(err, &se) {
		t.Fatalf("poll 500 err = %v (%T), want pollStatusError", err, err)
	}
	if se.RetryAfter != 3*time.Second {
		t.Errorf("RetryAfter = %v, want 3s on a 500", se.RetryAfter)
	}
}
