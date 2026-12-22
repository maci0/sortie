package session

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestResolveLiveDirBlocksRestore pins the stat pass the restore fallback
// reads first: one session whose recorded Dir still exists makes this
// machine's sessions live, so a repo at another path gets the no-session
// error for the operator to choose from, never a restored session whose Dir
// this machine lacks. With that Dir gone the same store falls back again,
// newest first: the existence of every Dir decides.
func TestResolveLiveDirBlocksRestore(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	base := t.TempDir()
	moved := filepath.Join(base, "moved")
	if err := os.MkdirAll(moved, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"remote", "add", "origin", "git@github.com:o/a.git"},
	} {
		cmd := exec.Command("git", append([]string{"-C", moved}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	st := Store{Dir: t.TempDir()}
	t0 := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	restored := &Session{ID: NewID(t0), Backend: "ssh", Repo: "o/a",
		Dir: "/nonexistent-old-machine/repo", Created: t0}
	// Same repo, newest, Dir exists here: a live checkout, not a restore.
	live := &Session{ID: NewID(t0.Add(time.Hour)), Backend: "ssh", Repo: "o/a",
		Dir: filepath.Join(base, "live"), Created: t0.Add(time.Hour)}
	if err := os.MkdirAll(live.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Session{restored, live} {
		if err := st.Save(s); err != nil {
			t.Fatal(err)
		}
	}
	if s, err := st.Resolve("", moved); err == nil {
		t.Errorf("Resolve(%q) picked %s while %s exists, want the operator's choice", moved, s.ID, live.Dir)
	}
	if err := os.RemoveAll(live.Dir); err != nil {
		t.Fatal(err)
	}
	got, err := st.Resolve("", moved)
	if err != nil || got.ID != live.ID {
		t.Errorf("Resolve(%q) with every Dir gone = %v, %v; want newest %s", moved, got, err, live.ID)
	}
}
