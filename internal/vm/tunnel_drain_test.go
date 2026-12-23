package vm

import (
	"context"
	"slices"
	"testing"
	"time"
)

type fakeClient struct {
	calls []string
	dead  bool // the peer never confirms
}

func (f *fakeClient) DrainTCP(ctx context.Context) error {
	f.calls = append(f.calls, "drain")
	if f.dead {
		<-ctx.Done()
	}
	return ctx.Err()
}

func (f *fakeClient) Close() error { f.calls = append(f.calls, "close"); return nil }

// Closing the client first drops the connection's end, and the machine keeps running its commands.
func TestTunnelDrainsBeforeClose(t *testing.T) {
	setVar(t, &drainLimit, 50*time.Millisecond)
	for _, dead := range []bool{false, true} {
		c := &fakeClient{dead: dead}
		closed := make(chan struct{})
		go func() { _ = drainedTunnel{c}.Close(); close(closed) }()
		select {
		case <-closed:
		case <-time.After(5 * time.Second):
			t.Fatalf("dead=%v: Close waited for the peer", dead)
		}
		if want := []string{"drain", "close"}; !slices.Equal(c.calls, want) {
			t.Errorf("dead=%v: calls = %v, want %v", dead, c.calls, want)
		}
	}
}
