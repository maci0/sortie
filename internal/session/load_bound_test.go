package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Load names oversized records as corrupt so List skips them without
// buffering the whole record. Records under the cap still load.
func TestLoadRejectsOversizedFile(t *testing.T) {
	t.Parallel()
	st := Store{Dir: t.TempDir()}
	s := &Session{ID: NewID(time.Now()), Backend: "ssh", Repo: "o/a", Dir: "/r/a"}
	if err := st.Save(s); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(st.Dir, s.ID+".json")
	// Padding JSON ignores: only the size is wrong with the record.
	record, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	big := append(record, strings.Repeat(" ", maxSessionFileBytes)...)
	if err := os.WriteFile(path, big, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Load(s.ID); err == nil || !strings.Contains(err.Error(), "corrupt: file exceeds") {
		t.Errorf("Load(oversized) err = %v, want corrupt", err)
	}
	if _, err := st.List(); err == nil || len(mustList(t, st)) != 0 {
		t.Errorf("List with only oversized file: err = %v, want named corrupt and no sessions", err)
	}
}

func mustList(t *testing.T, st Store) []*Session {
	t.Helper()
	all, _ := st.List()
	return all
}
