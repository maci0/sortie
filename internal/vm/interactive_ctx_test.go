package vm

import (
	"context"
	"errors"
	"testing"
)

// A cancelled ctx must end Interactive at once, not hang on the PTY run:
// Attach's caller owns the signal ctx (Ctrl-C/SIGTERM), and, as in RunCtx,
// ctx ending closes the connection. The entry check pins the
// already-cancelled half without a terminal.
func TestInteractiveCancelledCtx(t *testing.T) {
	_, s := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	v, err := Dial(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	cancel()
	if err := v.Interactive(ctx, "sleep 4"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Interactive(cancelled) = %v, want context.Canceled", err)
	}
}
