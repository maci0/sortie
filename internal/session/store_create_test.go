package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/textbound"
)

// TestMissingDirs pins the first-save chain snapshot: levels that do not
// exist yet are listed deepest-first, existing levels stop the walk, and
// a fully existing store dir yields nothing (no ancestor fsyncs owed).
func TestMissingDirs(t *testing.T) {
	t.Parallel()
	existing := t.TempDir()
	if got := textbound.MissingDirs(existing); len(got) != 0 {
		t.Errorf("textbound.MissingDirs(existing) = %v, want none", got)
	}
	dir := filepath.Join(existing, "nested", "sortie")
	got := textbound.MissingDirs(dir)
	want := []string{dir, filepath.Join(existing, "nested")}
	if len(got) != len(want) {
		t.Fatalf("textbound.MissingDirs(%s) = %v, want %v", dir, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("MissingDirs[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

// The first save into a store dir whose parents do not exist yet must land
// a loadable session with the tightened modes: the path save()'s ancestor
// fsyncs protect.
func TestSaveCreatesNestedStore(t *testing.T) {
	t.Parallel()
	st := Store{Dir: filepath.Join(t.TempDir(), "state", "sortie")}
	t0 := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	s := &Session{ID: NewID(t0), Backend: "ssh", Repo: "o/a", Dir: "/r/a", Created: t0}
	if err := st.Save(s); err != nil {
		t.Fatalf("Save into a fresh nested store: %v", err)
	}
	loaded, err := st.Load(s.ID)
	if err != nil {
		t.Fatalf("Load after first save: %v", err)
	}
	if loaded.ID != s.ID {
		t.Errorf("loaded ID = %q, want %q", loaded.ID, s.ID)
	}
	fi, err := os.Stat(st.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Errorf("store dir mode = %o, want 700", fi.Mode().Perm())
	}
	// Second save: chain exists, no ancestor sync owed, still loads.
	if err := st.Save(s); err != nil {
		t.Fatalf("second Save: %v", err)
	}
	if got := textbound.MissingDirs(st.Dir); len(got) != 0 {
		t.Errorf("MissingDirs after create = %v, want none", got)
	}
}

// TestMissingDirsChainShape pins the first-save chain: the store dir itself
// is in the list, so save() syncs it in its parent. Otherwise its entry
// stays unsynced, and power loss can roll an acked first session back to
// "no store dir at all" after the launch provisioned a machine and deploy key.
func TestMissingDirsChainShape(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	dir := filepath.Join(parent, "state", "sortie")
	got := textbound.MissingDirs(dir)
	want := []string{dir, filepath.Join(parent, "state")}
	if len(got) != len(want) {
		t.Fatalf("textbound.MissingDirs(%s) = %v, want %v", dir, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("MissingDirs[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := textbound.MissingDirs(dir); len(got) != 0 {
		t.Errorf("textbound.MissingDirs(existing chain) = %v, want none", got)
	}
}
