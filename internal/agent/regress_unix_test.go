//go:build unix

package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestSupervisorSetReplacementGuardAndRace(t *testing.T) {
	stateDir := t.TempDir()
	events := newEventRing(64, "")
	sup := newSupervisor(stateDir, events)
	sup.tickEvery = 10 * time.Millisecond
	sup.retryBase = 10 * time.Millisecond

	ctx, cancel := context.WithCancel(t.Context())
	defer func() {
		cancel()
		sup.Wait()
	}()
	if err := sup.Start(ctx); err != nil {
		t.Fatal(err)
	}

	// Direct ownership check: stale entry cannot overwrite or delete replacement plan.
	oldDir := t.TempDir()
	newDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(oldDir, "exit-code"), []byte("0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sup.mu.Lock()
	stale := &supervisedEntry{id: "job-1", status: SupervisedStatus{Spec: SuperviseSpec{ID: "job-1", Dir: oldDir}}, done: make(chan struct{})}
	close(stale.done)
	sup.entries["job-1"] = stale
	stale.cancel = func() {}
	sup.mu.Unlock()

	wantSpec := SuperviseSpec{ID: "job-1", Dir: newDir, MaxRetries: 7}
	if _, err := sup.Set(wantSpec); err != nil {
		t.Fatal(err)
	}
	sup.removePlanIfCurrent(stale)
	if saved, err := sup.savePlanIfCurrent(stale, stale.status); err != nil || saved {
		t.Fatalf("stale savePlanIfCurrent = (%v, %v), want (false, nil)", saved, err)
	}
	b, err := os.ReadFile(sup.planPath("job-1"))
	if err != nil {
		t.Fatalf("new plan deleted by stale entry: %v", err)
	}
	var got SupervisedStatus
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Spec.Dir != newDir || got.Spec.MaxRetries != 7 {
		t.Fatalf("plan spec = %+v, want %+v", got.Spec, wantSpec)
	}

	// Repeated rapid Set replacements while old entries are finishing.
	var lastDir string
	for i := range 15 {
		d := t.TempDir()
		if i < 14 {
			if err := os.WriteFile(filepath.Join(d, "exit-code"), []byte("0\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		} else {
			lastDir = d
		}
		if _, err := sup.Set(SuperviseSpec{
			ID:         "churn-1",
			Dir:        d,
			MaxRetries: i,
			ReleaseAt:  time.Now().Add(time.Hour).Unix(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	b, err = os.ReadFile(sup.planPath("churn-1"))
	if err != nil {
		t.Fatalf("final replacement plan missing: %v", err)
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Spec.Dir != lastDir || got.Spec.MaxRetries != 14 {
		t.Fatalf("final plan = %+v, want dir=%s retries=14", got.Spec, lastDir)
	}
	if !sup.Cancel("churn-1") {
		t.Fatal("expected Cancel to return true")
	}
	if _, err := os.Stat(sup.planPath("churn-1")); !os.IsNotExist(err) {
		t.Fatalf("plan still exists after Cancel: %v", err)
	}
}

func TestSupervisorTimedOutSleepsUntilReleaseAt(t *testing.T) {
	stateDir := t.TempDir()
	events := newEventRing(16, "")
	sup := newSupervisor(stateDir, events)
	sup.tickEvery = 10 * time.Millisecond
	now := time.Unix(1000, 0)
	sup.now = func() time.Time { return now }

	dir := t.TempDir()
	releaseAt := int64(4600) // 1 hour later
	e := &supervisedEntry{
		id: "to-1",
		status: SupervisedStatus{
			Spec: SuperviseSpec{
				ID:        "to-1",
				Dir:       dir,
				TimeoutAt: 900,
				ReleaseAt: releaseAt,
			},
		},
		cancel: func() {},
		done:   make(chan struct{}),
	}
	sup.entries["to-1"] = e

	done, wait := sup.stepEntry(t.Context(), e)
	if done {
		t.Fatal("expected timed-out entry with future ReleaseAt not to be done")
	}
	if wait != time.Hour {
		t.Fatalf("wait after timeout = %v, want 1h", wait)
	}
	// Subsequent step while still timed out keeps sleeping until ReleaseAt.
	now = time.Unix(2000, 0)
	done, wait = sup.stepEntry(t.Context(), e)
	if done || wait != 2600*time.Second {
		t.Fatalf("step while TimedOut = (%v, %v), want (false, 2600s)", done, wait)
	}
	// Once ReleaseAt arrives, entry releases and completes.
	now = time.Unix(releaseAt, 0)
	done, _ = sup.stepEntry(t.Context(), e)
	if !done || !e.status.Released || !e.status.Done {
		t.Fatalf("step at ReleaseAt: done=%v status=%+v", done, e.status)
	}
}

func TestControlLockHeld(t *testing.T) {
	dir := t.TempDir()
	if controlLockHeld(dir) {
		t.Fatal("expected false when no lock file exists")
	}
	lockPath := filepath.Join(dir, ".control.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if controlLockHeld(dir) {
		t.Fatal("expected false when lock file is unlocked")
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if !controlLockHeld(dir) {
		t.Fatal("expected true while exclusive flock is held")
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if controlLockHeld(dir) {
		t.Fatal("expected false after flock released")
	}
}
