package vm

import (
	"context"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/retry"
)

// TestDialSleepThreadsIntoRetryPolicy pins the seam: vm.DialSleep (mirrored
// from cli.App.Sleep by dispatch) reaches retry.Do's backoff, so a seeded
// run's dial retries step virtual time. An unreachable port with a 1h
// package policy completes instantly through the recording fake; a policy
// Sleep still wins over the package one.
func TestDialSleepThreadsIntoRetryPolicy(t *testing.T) {
	oldRetry, oldSleep := DialRetry, DialSleep
	defer func() { DialRetry, DialSleep = oldRetry, oldSleep }()
	DialRetry = retry.Policy{Attempts: 2, Base: time.Hour}
	var waits []time.Duration
	DialSleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
	_, s := setup(t)
	s.Addr = "127.0.0.1:1" // nothing listens: every attempt fails fast
	start := time.Now()
	if _, err := Dial(context.Background(), s); err == nil {
		t.Fatal("Dial to 127.0.0.1:1 succeeded, want refusal")
	}
	if len(waits) != 1 || waits[0] != time.Hour {
		t.Errorf("waits = %v, want [1h0m0s] through DialSleep", waits)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("dial backoff burned %v real time; DialSleep must step virtual time", d)
	}
	// Per-policy Sleep wins over the package seam.
	waits = nil
	var sessWaits []time.Duration
	DialRetry = retry.Policy{Attempts: 2, Base: time.Hour, Sleep: func(_ context.Context, d time.Duration) error {
		sessWaits = append(sessWaits, d)
		return nil
	}}
	if _, err := Dial(context.Background(), s); err == nil {
		t.Fatal("Dial to 127.0.0.1:1 succeeded, want refusal")
	}
	if len(sessWaits) != 1 || len(waits) != 0 {
		t.Errorf("policy waits = %v, package waits = %v, want policy-only", sessWaits, waits)
	}
}

// TestAttachWaitThreadsIntoDialSleep pins the reconnect seam: attachWait
// (Attach's 1s pause between attempts) uses DialSleep when set, so a seeded
// run's reconnects step virtual time; nil restores the real timer, and a
// cancelled ctx surfaces at once.
func TestAttachWaitThreadsIntoDialSleep(t *testing.T) {
	old := DialSleep
	defer func() { DialSleep = old }()
	DialSleep = nil
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if err := attachWait(ctx); err == nil {
		t.Fatal("attachWait with cancelled ctx succeeded on real timer")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("cancelled attachWait took %v; real timer path must honor ctx", d)
	}
	var got []time.Duration
	DialSleep = func(_ context.Context, d time.Duration) error { got = append(got, d); return nil }
	start = time.Now()
	if err := attachWait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != time.Second {
		t.Errorf("attachWait waits = %v, want [1s] through DialSleep", got)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("attachWait burned %v real time; DialSleep must step virtual time", d)
	}
}
