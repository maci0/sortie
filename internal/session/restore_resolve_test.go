package session

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestResolveRestoredMovedRepo checks the restore path docs/recovery.md
// promises: a state dir restored from a home backup onto a new machine
// records the old absolute repo path, which no longer exists. Resolve by
// path misses, so the restored session must be reachable from the
// (re-cloned) repo at its new path (matched by GitHub repo identity, newest
// first), while a different repo's session is never picked. A differing
// live Dir blocks the fallback (a real different repo, not a restore), so
// Resolve's stat pass before reading the remote must still see it.
func TestResolveRestoredMovedRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	base := t.TempDir()
	newRepo := filepath.Join(base, "moved")
	if err := os.MkdirAll(newRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", newRepo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("remote", "add", "origin", "git@github.com:o/a.git")

	st := Store{Dir: t.TempDir()}
	t0 := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	// Restored session: recorded Dir is the old machine's path, gone here.
	old := &Session{ID: NewID(t0), Backend: "ssh", Repo: "o/a", Dir: "/nonexistent-old-machine/repo", Created: t0}
	other := &Session{ID: NewID(t0.Add(time.Hour)), Backend: "ssh", Repo: "o/other", Dir: "/nonexistent-old-machine/other", Created: t0.Add(time.Hour)}
	if err := st.Save(old); err != nil {
		t.Fatal(err)
	}
	if err := st.Save(other); err != nil {
		t.Fatal(err)
	}
	got, err := st.Resolve("", newRepo)
	if err != nil {
		t.Fatalf("Resolve(moved repo) = %v, want the restored o/a session", err)
	}
	if got.ID != old.ID {
		t.Errorf("Resolve(moved repo) picked %s (repo %s), want restored %s", got.ID, got.Repo, old.ID)
	}
	// A session of the same repo whose Dir still exists is a live checkout elsewhere,
	// not a restored one: the fallback must not pick it.
	live := filepath.Join(base, "live")
	if err := os.MkdirAll(live, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := st.Save(&Session{ID: NewID(t0.Add(2 * time.Hour)), Backend: "ssh", Repo: "o/a", Dir: live, Created: t0.Add(2 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if s, err := st.Resolve("", newRepo); err == nil {
		t.Errorf("Resolve(moved repo) = %v with a live Dir recorded, want no-session error", s)
	}
	// Cross-repo guard, second half: a repo with no matching session picks none.
	notRepo := filepath.Join(base, "notrepo")
	if err := os.MkdirAll(notRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Resolve("", notRepo); err == nil {
		t.Error("Resolve(unrelated dir) succeeded, want no-session error")
	}
}
