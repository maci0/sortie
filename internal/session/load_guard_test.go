package session

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestLoadRefusesWidePermissions is the deny side of Load's ownership
// chokepoint (openSessionFile): a session file wider than save()'s 0600 is
// not this user's private record (another local user planted or widened
// it), so Load/List/Resolve must refuse it rather than act on its
// addr/workdir/deploy-key fields. Windows has no portable perm bits, so
// there the 0644 chmod is a no-op signal.
func TestLoadRefusesWidePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no portable perm bits on Windows; the unix guard owns this check")
	}
	st := Store{Dir: t.TempDir()}
	t0 := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	s := &Session{ID: NewID(t0), Backend: "ssh", Transport: TransportSSH, Repo: "o/a", Dir: "/r/a", Addr: "host.example:22", Created: t0}
	if err := st.Save(s); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(st.Dir, s.ID+".json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Load(s.ID); err == nil {
		t.Error("Load of a 0644 session file succeeded, want refusal")
	}
	// List must name it like any corrupt file, not silently act on it.
	if all, err := st.List(); err == nil || len(all) != 0 || !strings.Contains(err.Error(), s.ID) {
		t.Errorf("List = %v, %v; want the wide-perm file named and skipped", all, err)
	}
}

// A planted symlink at the session path must not redirect Load outside the
// store's own files (O_NOFOLLOW on unix, Lstat refusal on Windows).
func TestLoadRefusesSymlink(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	t0 := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	s := &Session{ID: NewID(t0), Backend: "ssh", Repo: "o/a", Dir: "/r/a", Created: t0}
	if err := st.Save(s); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(st.Dir, s.ID+".json")
	real := target + ".real"
	if err := os.Rename(target, real); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, target); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := st.Load(s.ID); err == nil {
		t.Error("Load of a symlinked session file succeeded, want refusal")
	}
	if _, err := st.Resolve(s.ID, ""); err == nil {
		t.Error("Resolve of a symlinked session file succeeded, want refusal")
	}
}
