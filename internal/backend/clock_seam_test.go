package backend

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// With lockNow/lockSleep set, the acquire deadline runs on virtual time: a
// held lock times out after virtual lockTimeout without real waiting, and the
// poll loop never calls time.Sleep.
func TestTrustLockVirtualClock(t *testing.T) {
	oldTimeout, oldNow, oldSleep := lockTimeout, lockNow, lockSleep
	defer func() { lockTimeout, lockNow, lockSleep = oldTimeout, oldNow, oldSleep }()
	lockTimeout = 10 * time.Second
	target := filepath.Join(t.TempDir(), "settings.json")
	holder, err := acquireTrustLock(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.release()

	now := time.Now()
	base := now
	polls := 0
	lockNow = func() time.Time { return now }
	lockSleep = func(d time.Duration) {
		polls++
		now = now.Add(d) // virtual step: 5ms poll, 10s deadline needs 2000 polls
		if polls > 100000 {
			now = now.Add(time.Hour) // safety: never spin forever if seam regresses
		}
	}
	if _, err := acquireTrustLock(t.Context(), target); err == nil {
		t.Fatal("second acquire succeeded on virtual clock while holder held lock")
	}
	if polls == 0 {
		t.Fatal("lockSleep never called: poll loop bypassed the seam")
	}
	if now.Sub(base) < lockTimeout {
		t.Errorf("virtual clock advanced %s, want >= lockTimeout %s", now.Sub(base), lockTimeout)
	}
	// Holder's file untouched by the timed-out waiter.
	if _, err := holder.f.Stat(); err != nil {
		t.Fatal(err)
	}
}

// TestRPCNowTime checks the default RPC clock: nil rpcNow tracks wall
// time; a set rpcNow wins byte-for-byte.
func TestRPCNowTime(t *testing.T) {
	old := rpcNow
	defer func() { rpcNow = old }()
	rpcNow = nil
	if d := time.Until(rpcNowTime()); d < -time.Minute || d > time.Minute {
		t.Errorf("default rpcNowTime skew = %s, want ~0", d)
	}
	fixed := time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
	rpcNow = func() time.Time { return fixed }
	if got := rpcNowTime(); !got.Equal(fixed) {
		t.Errorf("injected rpcNowTime = %v, want %v", got, fixed)
	}
}

// SetLockClock (fed App.Now/App.Sleep at dispatch) makes a held trust lock
// time out on virtual time, paired both ways: the injected clock advances
// by exactly the waits through the injected sleep, and nil restores the
// real clock/timer.
func TestSetLockClockMirrorsAppClock(t *testing.T) {
	oldTimeout, oldNow, oldSleep := lockTimeout, lockNow, lockSleep
	defer func() { lockTimeout, lockNow, lockSleep = oldTimeout, oldNow, oldSleep }()
	lockTimeout = 10 * time.Second
	target := filepath.Join(t.TempDir(), "settings.json")
	holder, err := acquireTrustLock(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.release()

	now := time.Now()
	var waits []time.Duration
	SetLockClock(
		func() time.Time { return now },
		func(_ context.Context, d time.Duration) error { waits = append(waits, d); now = now.Add(d); return nil },
	)
	start := time.Now()
	if _, err := acquireTrustLock(t.Context(), target); err == nil {
		t.Fatal("second acquire succeeded on mirrored clock while holder held lock")
	}
	if len(waits) == 0 {
		t.Fatal("SetLockClock sleep never called: poll loop bypassed the mirror")
	}
	var total time.Duration
	for _, w := range waits {
		total += w
	}
	if total < lockTimeout {
		t.Errorf("mirrored virtual waits = %s, want >= lockTimeout %s", total, lockTimeout)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("held-lock acquire burned %v real time; mirror must step virtual time", d)
	}
	SetLockClock(nil, nil)
	if lockNow != nil || lockSleep != nil {
		t.Error("SetLockClock(nil, nil) must restore real clock/timer, got non-nil seam")
	}
}
