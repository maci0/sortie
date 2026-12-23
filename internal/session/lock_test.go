package session

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// A rename during a launch reads and rewrites the record the launch is still filling in: neither
// may put back what the other replaced, or the machine and its deploy key lose their only record.
func TestRenameDuringLaunchKeepsBothChanges(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	launching := namedSession("1207-150000", "start")
	if err := st.SaveNew(launching); err != nil {
		t.Fatal(err)
	}
	launching.Profile = ""
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range 25 {
			launching.DeployKeyID = int64(i + 1)
			if err := st.Save(launching); err != nil {
				t.Error(err)
				return
			}
			if got, err := st.Load(launching.ID); err != nil || got.DeployKeyID != launching.DeployKeyID {
				t.Errorf("save %d undone: %+v, %v", i, got, err)
				return
			}
		}
	})
	wg.Go(func() {
		for i := range 25 {
			name := fmt.Sprintf("name-%d", i)
			if err := st.Rename("1207-150000", name); err != nil {
				t.Error(err)
				return
			}
			if got, err := st.Load("1207-150000"); err != nil || got.Name != name {
				t.Errorf("rename %d undone: %+v, %v", i, got, err)
				return
			}
		}
	})
	wg.Wait()
}

// Every write waits for the store's lock, and acts on what the store holds once it has it.
func TestWritersWaitForStoreLock(t *testing.T) {
	const id = "1207-150000"
	for _, tc := range []struct {
		name  string
		write func(st Store) error
		check func(t *testing.T, st Store, err error)
	}{
		{"rename", func(st Store) error { return st.Rename(id, "new") }, func(t *testing.T, st Store, err error) {
			if got, lerr := st.Load(id); err != nil || lerr != nil || got.Name != "new" || got.Agent != "agent-1" {
				t.Errorf("Rename = %v, stored %+v, %v", err, got, lerr)
			}
		}},
		{"save", func(st Store) error { return st.Save(namedSession(id, "stale")) }, func(t *testing.T, st Store, err error) {
			if got, lerr := st.Load(id); err != nil || lerr != nil || got.Name != "other" {
				t.Errorf("Save = %v, stored %+v, %v", err, got, lerr)
			}
		}},
		{"claim", func(st Store) error { return st.SaveNew(namedSession("1207-160000", "other")) }, func(t *testing.T, st Store, err error) {
			if err == nil || !strings.Contains(err.Error(), "already in use") {
				t.Errorf("SaveNew = %v, want the name refused", err)
			}
		}},
		{"remove", func(st Store) error { return st.Remove(id) }, func(t *testing.T, st Store, err error) {
			if err != nil || st.Exists(id) {
				t.Errorf("Remove = %v, exists %v", err, st.Exists(id))
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := Store{Dir: t.TempDir()}
			if err := st.SaveNew(namedSession(id, "old")); err != nil {
				t.Fatal(err)
			}
			unlock, err := st.lock()
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- tc.write(st) }()
			select {
			case err := <-done:
				t.Fatalf("wrote while another process held the store: %v", err)
			case <-time.After(100 * time.Millisecond):
			}
			held := namedSession(id, "other")
			held.Agent = "agent-1"
			if err := st.replace(held); err != nil {
				t.Fatal(err)
			}
			unlock()
			tc.check(t, st, <-done)
		})
	}
}

// A rename that waited out a removal must not bring the record back: its machine is gone.
func TestRenameAfterRemove(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	s := namedSession("1207-150000", "old")
	if err := st.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	unlock, err := st.lock()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- st.Rename(s.ID, "new") }()
	time.Sleep(50 * time.Millisecond)
	if err := os.Remove(st.path(s.ID)); err != nil {
		t.Fatal(err)
	}
	unlock()
	if err := <-done; !errors.As(err, new(NotFoundError)) || st.Exists(s.ID) {
		t.Errorf("Rename = %v, exists %v", err, st.Exists(s.ID))
	}
}

func TestStoreLockWaitIsBounded(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	unlock, err := st.lock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	defer func(d time.Duration) { storeLockWait = d }(storeLockWait)
	storeLockWait = 30 * time.Millisecond
	s := namedSession("1207-150000", "render")
	if err := st.SaveNew(s); err == nil || !strings.Contains(err.Error(), "locked by another") || st.Exists(s.ID) {
		t.Errorf("SaveNew = %v, exists %v", err, st.Exists(s.ID))
	}
}
