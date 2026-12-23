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

// A 503 carrying Retry-After sets the next poll wait as a floor (max with
// PollEvery), like the github and grok clients between retries: a 2s hint
// over a 1s interval waits 2s, not 1s.
func TestWaitAddressHonorsRetryAfter(t *testing.T) {
	t.Parallel()
	var waits []time.Duration
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintf(w, "{\"message\":\"tailcat=%s\"}", addr)
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL + "/", HTTP: srv.Client(), PollEvery: time.Second,
		Sleep: func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }}
	got, err := c.WaitAddress(context.Background(), "topic", time.Minute, func() error { return nil })
	if err != nil || got != addr {
		t.Fatalf("WaitAddress = %q, %v; want %q", got, err, addr)
	}
	if len(waits) != 1 || waits[0] != 2*time.Second {
		t.Errorf("waits = %v, want [2s] (Retry-After as floor over PollEvery)", waits)
	}
}

// Refused polls count toward a ban of the IP address, so a 429 pauses for a minute whatever it asks for.
func TestWaitAddressBacksOffAfter429(t *testing.T) {
	t.Parallel()
	for _, hint := range []string{"", "2"} {
		var waits []time.Duration
		c := &Client{Base: "https://ntfy.invalid/", PollEvery: time.Second,
			HTTP: &http.Client{Transport: inMemory(func(w http.ResponseWriter, _ *http.Request) {
				if len(waits) > 0 {
					fmt.Fprintf(w, `{"message":"tailcat=%s"}`, addr)
					return
				}
				if hint != "" {
					w.Header().Set("Retry-After", hint)
				}
				w.WriteHeader(http.StatusTooManyRequests)
			})},
			Sleep: func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }}
		got, err := c.WaitAddress(t.Context(), "topic", time.Hour, func() error { return nil })
		if err != nil || got != addr || len(waits) != 1 || waits[0] != time.Minute {
			t.Errorf("hint %q: %q, %v after %v, want one pause of a minute", hint, got, err, waits)
		}
	}
}

func TestWakeEndsPause(t *testing.T) {
	t.Parallel()
	wake := make(chan struct{}, 1)
	got := ""
	c := &Client{PollEvery: time.Hour, Wake: wake}
	poll := func(context.Context) (string, error) { return got, nil }
	addrGot, err := c.WaitWith(t.Context(), poll, 2*time.Hour, func() error {
		got = addr
		wake <- struct{}{}
		return nil
	})
	if err != nil || addrGot != addr {
		t.Errorf("WaitWith = %q, %v", addrGot, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	got = ""
	if _, err := c.WaitWith(ctx, poll, 2*time.Hour, func() error { cancel(); return nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled wait: %v", err)
	}
}

// A non-200 poll error carries its numeric code like the sibling clients'
// status errors, instead of living only in the rendered status text.
func TestPollErrorCarriesCode(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"code":40001,"message":"topic invalid"}`)
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL + "/", HTTP: http.DefaultClient}
	_, err := c.poll(context.Background(), "t")
	if err == nil {
		t.Fatal("poll 400 err = nil, want coded status error")
	}
	var se *pollStatusError
	if !errors.As(err, &se) || se.Code != http.StatusBadRequest {
		t.Errorf("poll err = %v (%T), want pollStatusError code 400", err, err)
	}
	if !strings.Contains(err.Error(), "400 Bad Request") || !strings.Contains(err.Error(), "topic invalid") {
		t.Errorf("err text %q lost status + body snippet", err)
	}
}
