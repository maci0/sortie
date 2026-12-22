package backend

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Without filesystem identity the stale-break must still not read elapsed
// time off the lock's mtime: a forward wall-clock step (NTP correction,
// manual `date` change, holder on a skewed clock) ages a live lock's mtime
// by hours, and an mtime-age check removes it under its holder. A
// no-(dev,ino) key with an hours-old mtime is treated like any unchanged
// file: the window starts at observe time. Pins the key shape that branch
// keys on; reaching the acquire-loop branch end-to-end needs a filesystem
// with no identity, and it shares the firstSeen window with the identity
// path.
func TestTrustLockNoIdentityKeyShape(t *testing.T) {
	aged := fileKey{mtime: time.Now().Add(-24 * time.Hour), size: 0}
	if aged.hasIdentity() {
		t.Fatal("zero dev+ino key reports identity; the no-identity stale branch would be unreachable")
	}
	// mtime-age arithmetic would read this fixture as stale.
	if d := time.Since(aged.mtime); d <= staleAfter {
		t.Fatalf("fixture mtime age %v must exceed staleAfter %v", d, staleAfter)
	}
	if _, err := os.Stat(filepath.Join(t.TempDir(), "missing.lock")); err == nil {
		t.Fatal("missing lock stat succeeded")
	}
}
