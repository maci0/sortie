package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// When every session file is corrupt, Resolve must name them (List's
// error), not collapse to "no sessions", which sends the operator to start
// a new run while a live machine and deploy key sit behind the file.
func TestResolveAllCorruptIsNotEmptyStore(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	if err := os.WriteFile(filepath.Join(st.Dir, "1207-150000.json"), []byte("not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Both shapes (repo-scoped and sole-session fallback) must surface
	// the corrupt file, never the empty-store message.
	for _, repo := range []string{"/tmp/some-repo", ""} {
		_, err := st.Resolve("", repo)
		if err == nil || strings.Contains(err.Error(), "no sessions") || !strings.Contains(err.Error(), "1207-150000") {
			t.Fatalf("Resolve(repo=%q) = %v, want the corrupt session named", repo, err)
		}
	}
	// A genuinely empty store still says "no sessions".
	if _, err := (Store{Dir: t.TempDir()}).Resolve("", "/tmp/some-repo"); err == nil || !strings.Contains(err.Error(), "no sessions") {
		t.Fatalf("empty-store Resolve = %v, want the no-sessions message", err)
	}
}

// Outside a repo only a sole session is picked. A file that cannot be read is a second session: rm
// or stop without an ID must not act on the readable one, which may be another repo's run.
func TestResolveOutsideRepoCountsUnreadableSession(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	good := &Session{ID: "1207-160000", Backend: "ssh", Dir: "/r/a"}
	if err := st.Save(good); err != nil {
		t.Fatal(err)
	}
	if s, err := st.Resolve("", ""); err != nil || s.ID != good.ID {
		t.Fatalf("sole session: %+v, %v", s, err)
	}
	if err := os.WriteFile(filepath.Join(st.Dir, "1207-150000.json"), []byte("not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err := st.Resolve("", ""); err == nil || !strings.Contains(err.Error(), "1207-150000") || !strings.Contains(err.Error(), "give an ID") {
		t.Errorf("Resolve beside an unreadable session = %+v, %v; want a refusal naming it", s, err)
	}
	if s, err := st.Resolve("", "/r/a"); err != nil || s.ID != good.ID {
		t.Errorf("Resolve by repo = %+v, %v; want %s", s, err, good.ID)
	}
}

// A restore or a sync tool can leave other .json files in the store (macOS writes "._ID.json").
// The error must name the file, or nobody can find what to delete.
func TestListNamesFileWithoutSessionID(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	for _, name := range []string{"._1207-150000.json", "copy\x1b[2J of 1207-150000.json"} {
		path := filepath.Join(st.Dir, name)
		if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := st.List()
		if err == nil || !strings.Contains(err.Error(), "1207-150000.json") || strings.Contains(err.Error(), "\x1b") {
			t.Errorf("List beside %q = %v, want the file named without its control characters", name, err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}
