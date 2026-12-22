package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func namedSession(id, name string) *Session {
	return &Session{ID: id, Name: name, Backend: "ssh", Transport: TransportSSH, Addr: "host:22", Profile: "bench"}
}

func TestLaunchSaveKeepsRename(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	launching := namedSession("1207-150000", "old")
	if err := st.SaveNew(launching); err != nil {
		t.Fatal(err)
	}
	if err := st.Rename(launching.ID, "new"); err != nil {
		t.Fatal(err)
	}
	launching.Agent = "agent-1"
	if err := st.Save(launching); err != nil {
		t.Fatal(err)
	}
	got, err := st.Load(launching.ID)
	if err != nil || got.Name != "new" || got.Agent != "agent-1" {
		t.Fatalf("stored %+v, %v", got, err)
	}
}

func TestNameLockOfKilledProcessExpires(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	lock := filepath.Join(st.Dir, ".name-render")
	if err := os.Mkdir(lock, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveNew(namedSession("1207-150000", "render")); err == nil {
		t.Fatal("ignored a held name lock")
	}
	old := time.Now().Add(-2 * nameLockAge)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveNew(namedSession("1207-150000", "render")); err != nil {
		t.Fatalf("stale name lock: %v", err)
	}
	if _, err := os.Stat(lock); err == nil {
		t.Error("name lock left behind")
	}
}

func TestNamedSessionsSurviveCorruptFile(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	if err := os.WriteFile(filepath.Join(st.Dir, "1207-140000.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := namedSession("1207-150000", "render")
	if err := st.SaveNew(s); err != nil {
		t.Fatalf("launch beside a corrupt file: %v", err)
	}
	if got, err := st.Named("render"); err != nil || got == nil || got.ID != s.ID {
		t.Fatalf("Named = %+v, %v", got, err)
	}
	if _, err := st.Named("other"); err == nil {
		t.Error("a missing name hid the corrupt file")
	}
	if err := st.SaveNew(namedSession("1207-160000", "render")); err == nil {
		t.Error("duplicate name accepted")
	}
}
