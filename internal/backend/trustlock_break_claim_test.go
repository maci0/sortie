package backend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A waiter may remove a stale lock only while it holds the break claim:
// unlocked, two waiters that observed the same stale key could both remove
// it, and the later Remove could land on the fresh lock the first created,
// leaving two holders writing one trust file.
func TestTrustLockBreakClaimSerializesWaiters(t *testing.T) {
	oldTimeout, oldNow, oldSleep := lockTimeout, lockNow, lockSleep
	t.Cleanup(func() { lockTimeout, lockNow, lockSleep = oldTimeout, oldNow, oldSleep })
	// Virtual polls burn the deadline fast (up to 100ms of clock per real
	// microsecond), so keep it far above the observation window.
	lockTimeout = 365 * 24 * time.Hour

	target := filepath.Join(t.TempDir(), "settings.json")
	if _, err := acquireTrustLock(t.Context(), target); err != nil {
		t.Fatal(err)
	} // a crashed holder: never released
	lockPath := target + ".lock"
	before, err := os.Stat(lockPath)
	if err != nil {
		t.Fatal(err)
	}

	// Stand in for a waiter mid-break.
	release, ok := claimBreak(lockPath)
	if !ok {
		t.Fatal("claimBreak refused a free claim")
	}
	if _, ok := claimBreak(lockPath); ok {
		t.Fatal("claimBreak took a claim another waiter holds")
	}

	// A virtual clock: the waiter observes the stale lock for far more than
	// staleAfter long before real time passes.
	now := time.Now()
	lockNow = func() time.Time { return now }
	lockSleep = func(d time.Duration) { now = now.Add(d) }
	type result struct {
		l   *trustLock
		err error
	}
	done := make(chan result, 1)
	go func() {
		l, err := acquireTrustLock(t.Context(), target)
		done <- result{l: l, err: err}
	}()
	time.Sleep(150 * time.Millisecond) // real time: the waiter polls past the stale window
	select {
	case res := <-done:
		if res.l != nil {
			res.l.release()
			t.Fatal("waiter acquired the lock while another holds the break claim")
		}
		t.Fatalf("waiter returned error while another holds the break claim: %v", res.err)
	default:
	}
	after, err := os.Stat(lockPath)
	if err != nil || lockFileKey(after) != lockFileKey(before) {
		t.Fatalf("waiter replaced the stale lock another waiter is breaking (%v)", err)
	}

	release()
	select {
	case res := <-done:
		if res.l == nil {
			t.Fatalf("waiter failed to acquire the crashed holder's lock after the claim was released: %v", res.err)
		}
		res.l.release()
	case <-time.After(5 * time.Second):
		t.Fatal("waiter never acquired after the claim was released")
	}
}

// A breaker that died leaves the claim file behind; the OS lock dies with it, so the next waiter
// takes the claim without any wall-clock reclaim, and release keeps the file for the same reason.
func TestTrustLockBreakClaimSurvivesCrashedBreaker(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "settings.json") + ".lock"
	claim := strings.TrimSuffix(lockPath, ".lock") + ".break"
	if err := os.WriteFile(claim, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(claim, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	release, ok := claimBreak(lockPath)
	if !ok {
		t.Fatal("claimBreak refused a claim no process holds")
	}
	release()
	if _, err := os.Stat(claim); err != nil {
		t.Fatalf("release removed the claim file: %v", err)
	}
	release, ok = claimBreak(lockPath)
	if !ok {
		t.Fatal("claimBreak could not re-take the kept claim file")
	}
	release()
}

// Exactly one of many simultaneous breakers may hold the claim; the held claim is what keeps two
// waiters from removing one stale lock in turn.
func TestTrustLockBreakClaimHasOneWinner(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "settings.json") + ".lock"
	const waiters = 8
	start := make(chan struct{})
	release := make(chan struct{})
	got := make(chan bool, waiters)
	for range waiters {
		go func() {
			<-start
			unlock, ok := claimBreak(lockPath)
			got <- ok
			if ok {
				<-release
				unlock()
			}
		}()
	}
	close(start)
	winners := 0
	for range waiters {
		if <-got {
			winners++
		}
	}
	close(release)
	if winners != 1 {
		t.Fatalf("claim winners = %d, want 1", winners)
	}
}
