package vm

import (
	"context"
	"testing"
	"time"
)

// Caller timeout closes the SSH session; OutputCtx must return instead of waiting out the remote sleep.
func TestOutputCtxCancelUnblocks(t *testing.T) {
	_, s := setup(t)
	v := dialTest(t, s)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond) // the command's, not the dial's
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := v.OutputCtx(ctx, "sleep 60"); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("cancelled sleep returned nil error")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("OutputCtx waited out the remote sleep after ctx cancellation")
	}
}
