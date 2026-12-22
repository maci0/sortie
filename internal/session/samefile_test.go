package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestResolveSameFileDir pins samePath's capability branch: when both paths
// exist, os.SameFile decides. A symlinked spelling of the repo dir (and, on
// a case-insensitive filesystem, a case variant) must resolve; a different
// existing directory must not.
func TestResolveSameFileDir(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	t0 := time.Now()
	repo := t.TempDir()
	if err := st.Save(&Session{ID: NewID(t0), Backend: "ssh", Dir: repo, Created: t0}); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if s, err := st.Resolve("", link); err != nil || s.Dir != repo {
		t.Errorf("Resolve(symlink %q) = %v, %v; want dir %q", link, s, err, repo)
	}
	if _, err := st.Resolve("", t.TempDir()); err == nil {
		t.Error("Resolve matched a different existing repo")
	}
}

// A session started without a repo (a script profile on an ssh server)
// records no Dir. It must never be picked as the session of the repo the
// operator stands in: an empty path cleans to ".", the current directory.
func TestResolveSkipsSessionWithoutDir(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	t0 := time.Now()
	if err := st.Save(&Session{ID: NewID(t0), Backend: "ssh", Profile: "shell", Created: t0}); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	t.Chdir(repo)
	if s, err := st.Resolve("", repo); err == nil {
		t.Errorf("Resolve(%q) picked session %s with no Dir", repo, s.ID)
	}
}

// A file another sortie process removes between List's directory read and
// its Load is gone, not corrupt: rm --all and ls must not fail on it.
func TestListSkipsFileRemovedMidListing(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	t0 := time.Now()
	keep, gone := &Session{ID: NewID(t0), Backend: "ssh", Created: t0}, &Session{ID: NewID(t0.Add(time.Second)), Backend: "ssh", Created: t0}
	for _, s := range []*Session{keep, gone} {
		if err := st.Save(s); err != nil {
			t.Fatal(err)
		}
	}
	orig := readStoreDir
	t.Cleanup(func() { readStoreDir = orig })
	readStoreDir = func(dir string) ([]os.DirEntry, error) {
		ents, err := orig(dir)
		if rerr := os.Remove(st.path(gone.ID)); rerr != nil {
			t.Fatal(rerr)
		}
		return ents, err
	}
	all, err := st.List()
	if err != nil || len(all) != 1 || all[0].ID != keep.ID {
		t.Errorf("List = %v, %v; want only %s and no error", all, err, keep.ID)
	}
}
