package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Two racing pulls of one session (double-click, retried script) both succeed
// and leave the same wip state; a shared ~/.sortie/ID/wip-index would
// interleave their rm/cp/add, corrupting the tree or failing spuriously.
func TestConcurrentPull(t *testing.T) {
	f := newFixture(t)
	repo := filepath.Join(f.remoteD, "repo")
	if err := os.WriteFile(filepath.Join(repo, "new.md"), []byte("fixed docs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Each pull gets its own App writers, as two CLI processes would: App is
	// single-goroutine (one Main), and sharing f.app's bytes.Buffers would
	// race the harness under -race, not the pull logic.
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: f.app.Store}
		wg.Go(func() { errs[i] = app.pull(context.Background(), f.s) })
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent pull %d: %v", i, err)
		}
	}
	if got := git(t, f.local, "show", "sortie-"+f.s.ID+"/wip:new.md"); got != "fixed docs" {
		t.Errorf("wip new.md = %q, want the pulled file", got)
	}
	// Sequential rerun converges to the same state.
	if err := f.run("pull", f.s.ID); err != nil {
		t.Fatalf("rerun pull: %v", err)
	}
	if got := git(t, f.local, "show", "sortie-"+f.s.ID+"/wip:new.md"); got != "fixed docs" {
		t.Errorf("wip new.md after rerun = %q", got)
	}
}

// Each pull replaces the snapshot refs, so a second one waits for the first.
func TestPullWaitsForAnotherPull(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(filepath.Join(f.remoteD, "repo", "new.md"), []byte("fixed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	unlock, err := f.app.lockPull(t.Context(), f.s.ID)
	if err != nil {
		t.Fatal(err)
	}
	waits := 0
	f.app.Sleep = func(context.Context, time.Duration) error {
		if waits++; waits == 2 {
			if refs := git(t, filepath.Join(f.remoteD, "repo"), "for-each-ref", "refs/sortie"); refs != "" {
				t.Errorf("the waiting pull wrote %s", refs)
			}
			unlock()
		}
		return nil
	}
	if err := f.app.pull(t.Context(), f.s); err != nil || waits != 2 {
		t.Fatalf("pull = %v after %d waits, want 2", err, waits)
	}
	if got := git(t, f.local, "show", "sortie-"+f.s.ID+"/wip:new.md"); got != "fixed" {
		t.Errorf("wip = %q", got)
	}
}
