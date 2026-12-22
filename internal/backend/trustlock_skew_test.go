package backend

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A future-dated lock mtime (clock step forward, holder on a skewed clock,
// restored file) must not make a live lock look stale and let a second
// holder in: staleness needs staleAfter of monotonic observation, so the
// waiter times out with the live holder's file untouched (the deadline here
// is below staleAfter; production keeps it above, see
// TestTrustLockRecoversCrashedHolder).
func TestTrustLockFutureMtimeDoesNotStaleBreakLiveLock(t *testing.T) {
	// Short acquire timeout (staleAfter is 30s, far above it) so the test
	// does not wait the production timeout on every `make test`.
	old := lockTimeout
	lockTimeout = 200 * time.Millisecond
	defer func() { lockTimeout = old }()
	target := filepath.Join(t.TempDir(), "settings.json")
	holder, err := acquireTrustLock(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.release()
	// Wall-clock age far past staleAfter.
	past := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(holder.path, past, past); err != nil {
		t.Fatal(err)
	}
	if _, err := acquireTrustLock(t.Context(), target); err == nil {
		t.Fatal("second acquire succeeded while live holder held lock (stale-break on wall-clock age)")
	}
	if _, err := os.Stat(holder.path); err != nil {
		t.Fatalf("live holder lock removed by waiter: %v", err)
	}
}
