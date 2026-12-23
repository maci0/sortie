package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStore(t *testing.T) {
	t.Parallel()
	st := Store{Dir: t.TempDir()}
	t0 := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	a := &Session{ID: NewID(t0), Backend: "grok", Repo: "o/a", Dir: "/r/a", Created: t0}
	b := &Session{ID: NewID(t0.Add(time.Minute)), Backend: "ssh", Repo: "o/b", Dir: "/r/b", Created: t0.Add(time.Minute)}
	for _, s := range []*Session{a, b} {
		if err := st.Save(s); err != nil {
			t.Fatal(err)
		}
	}
	all, err := st.List()
	if err != nil || len(all) != 2 || all[0].ID != b.ID {
		t.Fatalf("List = %v, %v; want newest (%s) first", all, err, b.ID)
	}
	loaded, err := st.Load(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Backend != "grok" || loaded.Repo != "o/a" || loaded.Dir != "/r/a" || !loaded.Created.Equal(t0) {
		t.Errorf("Load roundtrip = %+v, want backend grok repo o/a dir /r/a created %v", loaded, t0)
	}
	for _, tc := range []struct{ id, dir, want string }{
		{"", "/r/a", a.ID},   // newest for this repo
		{a.ID, "/r/b", a.ID}, // explicit id wins
	} {
		s, err := st.Resolve(tc.id, tc.dir)
		if err != nil || s.ID != tc.want {
			t.Errorf("Resolve(%q, %q) = %v, %v; want %s", tc.id, tc.dir, s, err, tc.want)
		}
	}
	if err := st.Remove(a.ID); err != nil || st.Exists(a.ID) {
		t.Errorf("Remove: %v, still exists %v", err, st.Exists(a.ID))
	}
	if s, err := st.Resolve("", ""); err != nil || s.ID != b.ID {
		t.Errorf("sole-session fallback: Resolve = %v, %v; want %s", s, err, b.ID)
	}
	if err := st.Remove(a.ID); err != nil {
		t.Errorf("Remove of a missing session: %v", err)
	}
	if _, err := st.Load(a.ID); err == nil {
		t.Error("Load of a removed session succeeded")
	}
}

func TestResolveNeverCrossesRepos(t *testing.T) {
	t.Parallel()
	st := Store{Dir: t.TempDir()}
	t0 := time.Now()
	for i, dir := range []string{"/r/a", "/r/b"} {
		if err := st.Save(&Session{ID: NewID(t0.Add(time.Duration(i) * time.Second)), Backend: "ssh", Dir: dir, Created: t0}); err != nil {
			t.Fatal(err)
		}
	}
	if s, err := st.Resolve("", "/r/c"); err == nil {
		t.Errorf("Resolve for a repo without sessions picked %s", s.ID)
	}
	if s, err := st.Resolve("", ""); err == nil {
		t.Errorf("Resolve outside a repo with two sessions picked %s", s.ID)
	}
}

func TestResolveEmpty(t *testing.T) {
	t.Parallel()
	if _, err := (Store{Dir: t.TempDir()}).Resolve("", ""); err == nil {
		t.Error("Resolve on an empty store succeeded")
	}
}

func TestResolveNFDDir(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	t0 := time.Now()
	nfc := "/r/café"
	nfd := "/r/café"
	if err := st.Save(&Session{ID: NewID(t0), Backend: "ssh", Dir: nfc, Created: t0}); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{nfd, nfc, nfd + "/"} {
		s, err := st.Resolve("", dir)
		if err != nil || s.Dir != nfc {
			t.Errorf("Resolve(%q) = %v, %v; want dir %q", dir, s, err, nfc)
		}
	}
	if _, err := st.Resolve("", "/r/cafex"); err == nil {
		t.Error("Resolve matched a different repo")
	}
}

func TestSaveRejectsNonUTF8Dir(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	for field, s := range map[string]*Session{
		"dir":  {ID: NewID(time.Now()), Backend: "ssh", Dir: "/repo/\xff\xfe"},
		"args": {ID: NewID(time.Now()), Backend: "ssh", Args: []string{"--prompt", "caf\xe9"}},
	} {
		if err := st.Save(s); err == nil || !strings.Contains(err.Error(), field+" is not valid UTF-8") {
			t.Errorf("Save of a non-UTF-8 %s = %v, want a refusal: JSON would corrupt it to U+FFFD", field, err)
		}
		if st.Exists(s.ID) {
			t.Errorf("Save wrote a session file with a corrupt %s", field)
		}
	}
	ok := &Session{ID: NewID(time.Now()), Backend: "ssh", Dir: "/r café", Branch: "café"}
	if err := st.Save(ok); err != nil {
		t.Fatal(err)
	}
	got, err := st.Load(ok.ID)
	if err != nil || got.Dir != ok.Dir || got.Branch != ok.Branch {
		t.Errorf("round-trip = %+v, %v; want dir %q branch %q", got, err, ok.Dir, ok.Branch)
	}
}

func TestStoreRejectsTraversalIDs(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	for _, id := range []string{"../evil", "..\\evil", "a/b", "", "-x", "a b"} {
		if err := st.Save(&Session{ID: id}); err == nil {
			t.Errorf("Save(%q) succeeded", id)
		}
		if _, err := st.Load(id); err == nil {
			t.Errorf("Load(%q) succeeded", id)
		}
		if err := st.Remove(id); err == nil {
			t.Errorf("Remove(%q) succeeded", id)
		}
		if st.Exists(id) {
			t.Errorf("Exists(%q) true for a rejected id", id)
		}
	}
	if _, err := os.Stat(filepath.Join(st.Dir, "..", "evil.json")); err == nil {
		t.Error("Save(../evil) wrote outside the store")
	}
}

func TestCorruptSessionFailsList(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	if err := os.MkdirAll(st.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(st.Dir, "1207-150000.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Load("1207-150000"); err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Errorf("Load corrupt = %v, want a corrupt error", err)
	}
	// List skips the corrupt file but names it: callers that must sweep
	// every session (rm --all) fail on this error, read-only callers
	// (ls, Resolve by repo) warn and use the survivors.
	all, err := st.List()
	if err == nil {
		t.Error("List over a corrupt session succeeded")
	}
	if len(all) != 0 {
		t.Errorf("List = %d sessions, want the corrupt one skipped", len(all))
	}
	// a non-.json sibling must not break List
	if err := os.WriteFile(filepath.Join(st.Dir, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(st.Dir, "1207-150000.json")); err != nil {
		t.Fatal(err)
	}
	if all, err := st.List(); err != nil || len(all) != 0 {
		t.Errorf("List with only notes.txt = %v, %v; want empty", all, err)
	}
}

// One corrupt file must not strand every other session: Resolve by repo and
// List's survivors still work, and rm --all's fail-closed check is List's
// returned error.
func TestCorruptSessionDoesNotBlockGood(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	t0 := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	good := &Session{ID: NewID(t0), Backend: "ssh", Repo: "o/a", Dir: "/r/a", Created: t0}
	if err := st.Save(good); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(st.Dir, "1207-150000.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	all, err := st.List()
	if err == nil || !strings.Contains(err.Error(), "1207-150000") {
		t.Fatalf("List err = %v, want the corrupt id named", err)
	}
	if len(all) != 1 || all[0].ID != good.ID {
		t.Fatalf("List survivors = %v, want just %s", all, good.ID)
	}
	s, err := st.Resolve("", "/r/a")
	if err != nil || s.ID != good.ID {
		t.Errorf("Resolve by repo past a corrupt file = %v, %v; want %s", s, err, good.ID)
	}
	if _, err := st.Load("1207-150000"); err == nil {
		t.Error("explicit Load of the corrupt id succeeded")
	}
}
