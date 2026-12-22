package backend

import (
	"os"
	"path/filepath"
	"testing"
)

// A predecessor's release must not remove a successor's lock file even
// when the successor reused the predecessor's inode number: identity
// alone adopts it, the versioned key does not.
func TestTrustLockReleaseKeepsSuccessorWithReusedInode(t *testing.T) {
	target := filepath.Join(t.TempDir(), "settings.json")
	a, err := acquireTrustLock(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(a.path); err != nil {
		t.Fatal(err)
	}
	b, err := acquireTrustLock(t.Context(), target)
	if err != nil {
		t.Fatalf("successor acquire: %v", err)
	}
	// If the filesystem recycles a's inode for b's file, only the versioned
	// key tells them apart. (Not every filesystem recycles here; the
	// assertion holds either way.)
	a.release()
	if _, err := os.Stat(b.path); err != nil {
		t.Fatalf("successor lock removed by predecessor release on reused inode: %v", err)
	}
	b.release()
	if _, err := os.Stat(b.path); !os.IsNotExist(err) {
		t.Fatalf("lock still present after owner release: %v", err)
	}
}
