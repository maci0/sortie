package backend

import (
	"os"
	"path/filepath"
	"testing"
)

// Release is idempotent. A holder's second release must not remove a
// successor's lock file re-created at the same path after the first
// release: the (dev,ino) check alone would adopt the successor's identity
// once ours is gone.
func TestTrustLockDoubleReleaseKeepsSuccessor(t *testing.T) {
	target := filepath.Join(t.TempDir(), "settings.json")
	a, err := acquireTrustLock(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	a.release()
	b, err := acquireTrustLock(t.Context(), target)
	if err != nil {
		t.Fatalf("successor acquire: %v", err)
	}
	a.release() // predecessor double release: must be a no-op
	if _, err := os.Stat(b.path); err != nil {
		t.Fatalf("successor lock removed by predecessor double release: %v", err)
	}
	b.release()
	if _, err := os.Stat(b.path); !os.IsNotExist(err) {
		t.Fatalf("lock still present after owner release: %v", err)
	}
}
