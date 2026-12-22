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
	expires := time.Now().Add(3 * time.Second)
	plan := monitorPlan{Created: f.s.Created, Deadline: time.Now(), Remove: true, Expires: expires}
	path := filepath.Join(f.app.Store.Dir, "supervisor", f.s.ID)
	if err := writeMonitorJSON(path, plan); err != nil {
		t.Fatal(err)
	}
	held := false
	f.app.Sleep = func(ctx context.Context, _ time.Duration) error {
		if _, err := os.Stat(filepath.Join(f.srv.Home, "stopped")); err == nil && f.app.Store.Exists(f.s.ID) {
			held = true
		}
		<-ctx.Done()
		return ctx.Err()
	}
	matches := func() bool { _, err := os.Stat(path); return err == nil }
	if status := runMonitor(t.Context(), f.app, f.s.ID, path, plan, matches); status != 0 || matches() {
		t.Fatalf("monitor = %d, pending = %v", status, matches())
	}
	if !held {
		t.Error("timed-out session was not stopped and held")
	}
	if time.Now().Before(expires) || f.app.Store.Exists(f.s.ID) {
		t.Error("session not removed at its TTL")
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
