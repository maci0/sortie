//go:build unix

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

// keptWorkload saves the fixture's session as a running script workload whose stub tmux session ends when killed.
func keptWorkload(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	f.s.Profile, f.s.Base, f.s.Workdir, f.s.Keep = "custom", "", "", true
	if err := f.app.Store.Save(f.s); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.remoteD, "exit-code")); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	tmux := "#!/bin/sh\ncase $1 in kill-session) touch \"$HOME/stopped\" ;; has-session) [ ! -e \"$HOME/stopped\" ] ;; esac\n"
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(tmux), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return f
}

func TestMonitorHoldsTimedOutSessionUntilTTL(t *testing.T) {
	f := keptWorkload(t)
	path := filepath.Join(f.app.Store.Dir, "supervisor", f.s.ID)
	matches := func() bool { _, err := os.Stat(path); return err == nil }
	monitor := func(ctx context.Context, ttl time.Duration) (int, time.Time) {
		t.Helper()
		expires := time.Now().Add(ttl)
		plan := monitorPlan{Created: f.s.Created, Deadline: time.Now(), Remove: true, Expires: expires}
		if err := writeMonitorJSON(path, plan); err != nil {
			t.Fatal(err)
		}
		return runMonitor(ctx, f.app, f.s.ID, path, plan, matches), expires
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	held := false
	f.app.Sleep = func(ctx context.Context, _ time.Duration) error {
		_, err := os.Stat(filepath.Join(f.srv.Home, "stopped"))
		held = err == nil && f.app.Store.Exists(f.s.ID)
		cancel()
		return ctx.Err()
	}
	if status, _ := monitor(ctx, time.Hour); status == 0 || !matches() || !held {
		t.Fatalf("monitor = %d, pending = %v, stopped and held = %v", status, matches(), held)
	}
	// The TTL can pass at any point here, even before the first stop.
	f.app.Sleep = func(ctx context.Context, _ time.Duration) error { <-ctx.Done(); return ctx.Err() }
	if status, expires := monitor(t.Context(), 100*time.Millisecond); status != 0 || matches() || time.Now().Before(expires) || f.app.Store.Exists(f.s.ID) {
		t.Fatalf("monitor = %d, pending = %v, session not removed at its TTL", status, matches())
	}
}

func TestForegroundTimeoutHandsTTLToMonitor(t *testing.T) {
	old := monitorExe
	t.Cleanup(func() { monitorExe = old })
	monitorExe = func() (string, error) { return exec.LookPath("true") }
	for _, tc := range []struct {
		name  string
		flags runFlags
		want  bool
	}{
		{"ttl", runFlags{timeout: time.Millisecond, ttl: time.Hour, autoRemove: true}, true},
		{"no ttl", runFlags{timeout: time.Millisecond}, false},
		{"uncollected downloads", runFlags{timeout: time.Millisecond, ttl: time.Hour, downloads: []transfer{{local: "x", remote: "x"}}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := keptWorkload(t)
			err := f.app.finishRun(t.Context(), f.s, tc.flags)
			if err == nil || !strings.Contains(err.Error(), "timed out, retained") {
				t.Fatalf("finishRun = %v", err)
			}
			b, err := os.ReadFile(filepath.Join(f.app.Store.Dir, "supervisor", f.s.ID))
			if (err == nil) != tc.want {
				t.Fatalf("monitor plan: %v, want one = %v", err, tc.want)
			}
			if !tc.want {
				return
			}
			var p monitorPlan
			if err := json.Unmarshal(b, &p); err != nil || !p.Remove || time.Until(p.Expires) < 59*time.Minute {
				t.Errorf("plan = %+v, %v", p, err)
			}
		})
	}
}

// unlockedSink records removal messages written without a's lock.
type unlockedSink struct {
	a        *App
	messages []string
}

func (w *unlockedSink) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "removed") && w.a.writeMu.TryLock() {
		w.a.writeMu.Unlock()
		w.messages = append(w.messages, string(p))
	}
	return len(p), nil
}

// Port forwards still report errors while the session is removed, so both must take the same lock.
func TestRunRemovalSharesErrorLock(t *testing.T) {
	f := keptWorkload(t)
	if err := os.WriteFile(filepath.Join(f.remoteD, "exit-code"), []byte("0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sink := &unlockedSink{a: f.app}
	f.app.Err = sink
	if err := f.app.finishRun(t.Context(), f.s, runFlags{autoRemove: true}); err != exitCode(0) || f.app.Store.Exists(f.s.ID) {
		t.Fatalf("finishRun = %v", err)
	}
	if len(sink.messages) != 0 {
		t.Errorf("written without the lock: %q", sink.messages)
	}
}

func TestMonitorRetriesUnreachableMachine(t *testing.T) {
	a := &App{}
	var slept time.Duration
	a.Sleep = func(ctx context.Context, d time.Duration) error { slept += d; return ctx.Err() }
	calls := 0
	do := func() error {
		if calls++; calls < 10 {
			return errors.New("unreachable")
		}
		return nil
	}
	present := func() bool { return true }
	if !a.monitorRetry(t.Context(), present, do) || calls != 10 || slept < 30*time.Minute {
		t.Fatalf("calls = %d over %s", calls, slept)
	}
	calls = 0
	if a.monitorRetry(t.Context(), present, func() error { calls++; return errors.New("gone") }) || calls != monitorTries {
		t.Fatalf("gave up after %d calls", calls)
	}
	if a.monitorRetry(t.Context(), func() bool { return false }, func() error { return errors.New("replaced plan") }) {
		t.Fatal("retried for a replaced plan")
	}
}

func TestMonitorEndsWithRemovedSession(t *testing.T) {
	for name, remove := range map[string]bool{"timeout": false, "ttl": true} {
		t.Run(name, func(t *testing.T) {
			f := keptWorkload(t)
			// A tmux session that cannot be stopped fails both the stop and the removal.
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\n[ \"$1\" != kill-session ]\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			plan := monitorPlan{Created: f.s.Created, Deadline: time.Now(), Remove: remove}
			path := filepath.Join(f.app.Store.Dir, "supervisor", f.s.ID)
			if err := writeMonitorJSON(path, plan); err != nil {
				t.Fatal(err)
			}
			waits := 0
			f.app.Sleep = func(ctx context.Context, _ time.Duration) error {
				if waits++; waits == 1 {
					if err := f.app.Store.Remove(f.s.ID); err != nil { // sortie rm --force
						t.Error(err)
					}
				}
				return ctx.Err()
			}
			matches := func() bool { _, err := os.Stat(path); return err == nil }
			if status := runMonitor(t.Context(), f.app, f.s.ID, path, plan, matches); status != 0 || matches() || waits != 1 {
				t.Fatalf("monitor = %d after %d waits, pending = %v", status, waits, matches())
			}
		})
	}
}

// A failed worker that reconcile replaced, or that is being removed, must not be started again: its work
// would run twice, or run on after its session is gone. Nor one the user stopped: stop keeps the exit code.
func TestMonitorLeavesSupersededWorker(t *testing.T) {
	for _, name := range []string{"failed", "replaced", "removal during the backoff", "stop during the backoff"} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.s.Profile, f.s.Base, f.s.Workdir, f.s.Keep = "custom", "", "", true
			if err := f.app.Store.Save(f.s); err != nil {
				t.Fatal(err)
			}
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			if err := os.WriteFile(filepath.Join(f.remoteD, "launch.sh"), []byte("#!/bin/sh\ntouch started\necho 0 > exit-code\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			if name == "replaced" {
				next := &session.Session{ID: "1207-130000", Labels: []string{"compose-replaces=" + f.s.ID}, Backend: "ssh", Profile: "custom"}
				if err := f.app.Store.SaveNew(next); err != nil {
					t.Fatal(err)
				}
			}
			sleeps := 0
			var removal *operationJournal
			f.app.Sleep = func(ctx context.Context, _ time.Duration) error {
				sleeps++
				switch {
				case name == "stop during the backoff" && sleeps == 1:
					if err := f.app.control(ctx, f.s, "stop"); err != nil {
						t.Error(err)
					}
				case name != "removal during the backoff":
				case sleeps == 1:
					op, _, err := f.app.lockOperation(f.s.ID)
					if err != nil {
						t.Fatal(err)
					}
					removal = op
					if err := op.mark(f.s, opCleaning); err != nil {
						t.Error(err)
					}
				case sleeps == 2: // the monitor waits for the removal, which stops halfway
					removal.unlock()
				}
				return ctx.Err()
			}
			plan := monitorPlan{Created: f.s.Created, Retries: 1}
			path := filepath.Join(f.app.Store.Dir, "supervisor", f.s.ID)
			if err := writeMonitorJSON(path, plan); err != nil {
				t.Fatal(err)
			}
			matches := func() bool { _, err := os.Stat(path); return err == nil }
			if status := runMonitor(t.Context(), f.app, f.s.ID, path, plan, matches); status != 0 || matches() {
				t.Errorf("monitor = %d, pending = %v", status, matches())
			}
			_, err := os.Stat(filepath.Join(f.remoteD, "started"))
			if started := err == nil; started != (name == "failed") {
				t.Errorf("workload started again: %v", started)
			}
		})
	}
}

// Timers stand still while the computer sleeps. A deadline that passed meanwhile applies as soon as it wakes.
func TestMonitorDeadlinePassesDuringSleep(t *testing.T) {
	for name, tc := range map[string]struct {
		plan  monitorPlan
		ends  bool // the workload fails during the first sleep
		waits int
	}{
		"timeout":          {monitorPlan{}, false, 1},
		"ttl":              {monitorPlan{Remove: true}, false, 1},
		"timeout then ttl": {monitorPlan{Remove: true, Expires: time.Now().Add(3 * time.Hour)}, false, 2},
		"failed meanwhile": {monitorPlan{Remove: true, Retries: 1}, true, 1},
		"failed, then ttl": {monitorPlan{Remove: true, Retries: 1, Expires: time.Now().Add(3 * time.Hour)}, true, 2},
	} {
		t.Run(name, func(t *testing.T) {
			f := keptWorkload(t)
			if err := os.WriteFile(filepath.Join(f.remoteD, "launch.sh"), []byte("#!/bin/sh\ntouch \"$HOME/started\"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			plan, now := tc.plan, time.Now()
			plan.Created, plan.Deadline = f.s.Created, now.Add(time.Hour)
			path := filepath.Join(f.app.Store.Dir, "supervisor", f.s.ID)
			if err := writeMonitorJSON(path, plan); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			waits := 0
			f.app.Now = func() time.Time { return now }
			f.app.Sleep = func(ctx context.Context, _ time.Duration) error { // the lid is closed for two hours
				now = now.Add(2 * time.Hour)
				if waits++; waits > tc.waits {
					cancel()
				}
				if tc.ends {
					if err := os.WriteFile(filepath.Join(f.remoteD, "exit-code"), []byte("7\n"), 0o600); err != nil {
						t.Error(err)
					}
				}
				return ctx.Err()
			}
			matches := func() bool { _, err := os.Stat(path); return err == nil }
			if status := runMonitor(ctx, f.app, f.s.ID, path, plan, matches); status != 0 || matches() || waits != tc.waits {
				t.Errorf("monitor = %d after %d waits, pending = %v", status, waits, matches())
			}
			if _, err := os.Stat(filepath.Join(f.srv.Home, "stopped")); err != nil {
				t.Errorf("workload not stopped: %v", err)
			}
			if _, err := os.Stat(filepath.Join(f.srv.Home, "started")); err == nil {
				t.Error("workload started again after its deadline")
			}
			if exists := f.app.Store.Exists(f.s.ID); exists == plan.Remove {
				t.Errorf("session exists = %v", exists)
			}
			if code, ok := f.app.lastExit(f.s.ID); ok != tc.ends || ok && code != 7 {
				t.Errorf("recorded exit = %d, %v", code, ok)
			}
		})
	}
}

// As TestMonitorDeadlinePassesDuringSleep for a foreground run, which has no monitor.
func TestForegroundDeadlinePassesDuringSleep(t *testing.T) {
	old := monitorExe
	t.Cleanup(func() { monitorExe = old })
	monitorExe = func() (string, error) { return exec.LookPath("true") }
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		flags   runFlags
		ends    bool // the workload ends during the sleep
		want    string
		removed bool
	}{
		"timeout":          {runFlags{timeout: 2 * time.Hour}, false, "timed out, retained for recovery", false},
		"ttl":              {runFlags{ttl: 2 * time.Hour, autoRemove: true}, false, exitCode(124).Error(), true},
		"timeout then ttl": {runFlags{timeout: 2 * time.Hour, ttl: 12 * time.Hour, autoRemove: true}, false, "retained for recovery until its TTL", false},
		"ended meanwhile":  {runFlags{ttl: 2 * time.Hour, autoRemove: true}, true, exitCode(0).Error(), true},
	} {
		t.Run(name, func(t *testing.T) {
			f := keptWorkload(t)
			// The connection from before the sleep is lost, so the first poll after it fails.
			bin, lost := t.TempDir(), filepath.Join(t.TempDir(), "lost")
			stub := "#!/bin/sh\nif [ -e '" + lost + "' ]; then rm '" + lost + "'; exit 255; fi\nexec " + bash + " \"$@\"\n"
			if err := os.WriteFile(filepath.Join(bin, "bash"), []byte(stub), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var slept time.Duration
			polls := 0
			f.app.Now = func() time.Time { return asleep(t, time.Now(), slept) }
			f.app.Sleep = func(ctx context.Context, _ time.Duration) error {
				if polls++; polls == 1 {
					slept = 8 * time.Hour
					if err := os.WriteFile(lost, nil, 0o600); err != nil {
						t.Error(err)
					}
					if tc.ends {
						if err := os.WriteFile(filepath.Join(f.remoteD, "exit-code"), []byte("0\n"), 0o600); err != nil {
							t.Error(err)
						}
					}
				} else if polls == 5 {
					cancel()
				}
				return ctx.Err()
			}
			start := time.Now()
			if err := f.app.finishRun(ctx, f.s, tc.flags); err == nil || !strings.Contains(err.Error(), tc.want) || polls != 2 {
				t.Errorf("finishRun = %v after %d polls, want %q", err, polls, tc.want)
			}
			if _, err := os.Stat(filepath.Join(f.srv.Home, "stopped")); err != nil {
				t.Errorf("workload not stopped: %v", err)
			}
			if exists := f.app.Store.Exists(f.s.ID); exists == tc.removed {
				t.Errorf("session exists = %v", exists)
			}
			b, err := os.ReadFile(filepath.Join(f.app.Store.Dir, "supervisor", f.s.ID))
			if planned := err == nil; planned != (name == "timeout then ttl") {
				t.Errorf("monitor planned = %v", planned)
			} else if planned {
				var p monitorPlan
				if err := json.Unmarshal(b, &p); err != nil || p.Expires.Sub(start.Round(0)).Round(time.Minute) != tc.flags.ttl {
					t.Errorf("TTL ends at %s, %v; the run began at %s", p.Expires, err, start)
				}
			}
		})
	}
}

// sleptLaunch is a launch context whose deadline was set before the computer slept.
type sleptLaunch struct {
	context.Context
	deadline time.Time
}

func (c sleptLaunch) Deadline() (time.Time, bool) { return c.deadline, true }

func TestScheduleAfterSleepDuringLaunch(t *testing.T) {
	old := monitorExe
	t.Cleanup(func() { monitorExe = old })
	monitorExe = func() (string, error) { return exec.LookPath("true") }
	f := keptWorkload(t)
	ttl := asleep(t, time.Now().Add(2*time.Hour), -3*time.Hour) // it passed an hour ago
	if err := f.app.schedule(sleptLaunch{t.Context(), ttl}, f.s, runFlags{ttl: 2 * time.Hour, timeout: time.Hour}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(f.app.Store.Dir, "supervisor", f.s.ID))
	if err != nil {
		t.Fatal(err)
	}
	var p monitorPlan
	if err := json.Unmarshal(b, &p); err != nil || !p.Remove || !p.Deadline.Equal(ttl.Round(0)) || !p.Expires.IsZero() {
		t.Errorf("plan = %+v, %v; want the TTL %s first", p, err, ttl.Round(0))
	}
}
