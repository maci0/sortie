package session

import (
	"os"
	"path/filepath"
	"testing"
)

// Remove of a well-formed id whose store directory does not exist yet
// succeeds ("a missing file is not an error") rather than failing to sync
// the missing dir.
func TestRemoveMissingStoreDir(t *testing.T) {
	st := Store{Dir: filepath.Join(t.TempDir(), "nope", "store")}
	if err := st.Remove("20260102-150405"); err != nil {
		t.Fatalf("Remove on missing store dir: %v", err)
	}
	// The store dir need not be created either.
	if _, err := os.Stat(st.Dir); !os.IsNotExist(err) {
		t.Errorf("Remove created the store dir (%v)", err)
	}
	// A missing file in an existing store still succeeds.
	st2 := Store{Dir: t.TempDir()}
	if err := st2.Remove("20260102-150405"); err != nil {
		t.Fatalf("Remove missing file: %v", err)
	}
}
