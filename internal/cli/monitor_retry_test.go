//go:build unix

package cli

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestMonitorRetriesUnreachableMachine(t *testing.T) {
	a := &App{}
	var slept time.Duration
	a.Sleep = func(ctx context.Context, d time.Duration) error { slept += d; return ctx.Err() }
	calls := 0
	do := func() error {
		if calls++; calls < 10 {
			return errors.New("unreachable")
		}
		return nil
	}
	present := func() bool { return true }
	if !a.monitorRetry(t.Context(), present, do) || calls != 10 || slept < 30*time.Minute {
		t.Fatalf("calls = %d over %s", calls, slept)
	}
	calls = 0
	if a.monitorRetry(t.Context(), present, func() error { calls++; return errors.New("gone") }) || calls != monitorTries {
		t.Fatalf("gave up after %d calls", calls)
	}
	if a.monitorRetry(t.Context(), func() bool { return false }, func() error { return errors.New("replaced plan") }) {
		t.Fatal("retried for a replaced plan")
	}
}
