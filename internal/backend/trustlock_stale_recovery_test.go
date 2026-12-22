package backend

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Production lockTimeout must exceed staleAfter, else a waiter's deadline
// fires before any lock can be observed stale and a crashed holder's lock
// blocks every later launch.
func TestTrustLockProductionBoundsAllowRecovery(t *testing.T) {
	if lockTimeout <= staleAfter {
		t.Fatalf("production lockTimeout %s must exceed staleAfter %s (stale-break unreachable otherwise)", lockTimeout, staleAfter)
	}
}

// A crashed holder's lock (no release()) must be recoverable: a rerun
// (acquireTrustLock) breaks the stale lock and takes it instead of timing
// out on every retry. The virtual clock seam drives the wait: the waiter
// observes one unchanged lock inode for longer than staleAfter, the
// production stale-break condition (the production deadline outlasts it).
func TestTrustLockRecoversCrashedHolder(t *testing.T) {
	oldTimeout, oldNow, oldSleep := lockTimeout, lockNow, lockSleep
	defer func() { lockTimeout, lockNow, lockSleep = oldTimeout, oldNow, oldSleep }()
	// Deadline generous vs the 5ms virtual-time polls: stale-break
	// (staleAfter of observation) fires well inside it.
	lockTimeout = time.Minute

	target := filepath.Join(t.TempDir(), "settings.json")
	if _, err := acquireTrustLock(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	// Never released: a holder killed mid-write.

	now := time.Now()
	lockNow = func() time.Time { return now }
	lockSleep = func(d time.Duration) { now = now.Add(d) }

	l, err := acquireTrustLock(t.Context(), target)
	if err != nil {
		t.Fatalf("rerun acquire over crashed holder's lock: %v (stale lock must be breakable)", err)
	}
	defer l.release()
	if _, err := os.Stat(l.path); err != nil {
		t.Fatalf("recovered lock missing after acquire: %v", err)
	}
	// The recovered holder is exclusive: a third acquire under a short
	// deadline times out.
	lockTimeout = 50 * time.Millisecond
	if _, err := acquireTrustLock(t.Context(), target); err == nil {
		t.Fatal("third acquire entered alongside recovered holder")
	}
}
