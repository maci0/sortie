package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/textbound"
)

// Store failures never carry the raw $HOME path: the store lives under
// $HOME by default.
func TestStoreErrorsCollapseHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	store := Store{Dir: filepath.Join(home, ".local", "share", "sortie", "sessions")}
	// List on a missing store is nil; reading under a regular file fails.
	blocker := filepath.Join(home, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	st := Store{Dir: blocker}
	if _, err := st.List(); err == nil || strings.Contains(err.Error(), home) {
		t.Errorf("List error leaks home: %v", err)
	}
	if got := textbound.DisplayPath(store.Dir); strings.Contains(got, home) || !strings.HasPrefix(got, "~") {
		t.Errorf("DisplayPath = %q, want collapsed", got)
	}
}
