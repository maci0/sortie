package vm

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// TestKeepaliveVirtualSleepCancelled pins the virtual-cadence helper
// lifecycle: helpers run on a context tied to the keepalive goroutine
// (and, per iteration, to the winning reply), so Close ends an abandoned
// helper instead of leaving it parked in a Background wait until its
// virtual deadline fires, leaking one goroutine per abandoned wait.
func TestKeepaliveVirtualSleepCancelled(t *testing.T) {
	v := &VM{ssh: rawSSHClient(t, nil), done: make(chan struct{}), kaDone: make(chan struct{})}
	oldEvery := keepaliveEvery
	keepaliveEvery = 10 * time.Millisecond
	defer func() { keepaliveEvery = oldEvery }()

	// Only ctx cancellation ends this virtual sleep. The in-flight count
	// witnesses the leak: a Background helper stays parked here forever
	// after Close.
	var inflight atomic.Int32
	SetDialSleep(func(ctx context.Context, _ time.Duration) error {
		inflight.Add(1)
		defer inflight.Add(-1)
		<-ctx.Done()
		return ctx.Err()
	})
	defer SetDialSleep(nil)
	go v.keepalive(keepaliveEvery, keepaliveMisses)
	deadline := time.Now().Add(2 * time.Second)
	for inflight.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if inflight.Load() == 0 {
		t.Fatal("keepalive never started a virtual wait")
	}
	v.Close()
	deadline = time.Now().Add(2 * time.Second)
	for inflight.Load() != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if n := inflight.Load(); n != 0 {
		t.Fatalf("%d virtual-sleep helper(s) still parked after Close", n)
	}
}
