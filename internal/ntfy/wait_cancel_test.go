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

// Caller cancellation/deadline must stay errors.Is-visible (Main maps
// Ctrl-C to 130) instead of being masked as a generic address timeout.
func TestWaitAddressCallerCancelVisible(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "private body", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL + "/", HTTP: srv.Client(), PollEvery: time.Hour}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	if _, err := c.WaitAddress(ctx, "topic", time.Minute, func() error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("caller cancel err = %v, want context.Canceled", err)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel2()
	if _, err := c.WaitAddress(ctx2, "topic", time.Minute, func() error { return nil }); !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "0 empty, 1 failed, last HTTP error 503") || strings.Contains(err.Error(), "private body") {
		t.Fatalf("caller deadline err = %v, want context.DeadlineExceeded", err)
	}
}
