package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

// slotFixture writes a manifest and saves one session for each named slot of its project.
func slotFixture(t *testing.T, body string, slots ...string) (*App, *bytes.Buffer, string) {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "sortie.yaml")
	if err := os.WriteFile(file, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := readCompose(file)
	if err != nil {
		t.Fatal(err)
	}
	out := &bytes.Buffer{}
	a := &App{Store: session.Store{Dir: filepath.Join(dir, "state")}, Out: out, Err: &bytes.Buffer{}}
	for i, slot := range slots {
		s := &session.Session{ID: fmt.Sprintf("20261223-10000%d", i), Name: slot, Labels: []string{cfg.project, "compose-slot=" + slot},
			Backend: "ssh", Transport: session.TransportSSH, Addr: "127.0.0.1:1", Profile: "bench"}
		if err := a.Store.SaveNew(s); err != nil {
			t.Fatal(err)
		}
	}
	return a, out, file
}

func TestScaleRemovesSlotsAboveLoweredMaximum(t *testing.T) {
	body := "services:\n  worker:\n    backend: ssh\n    host: localhost\n    profile: bench\n    replicas: 2\npools:\n  worker:\n    max: %d\n"
	a, out, file := slotFixture(t, fmt.Sprintf(body, 4), "worker-1", "worker-2", "worker-3", "worker-4")
	cfg, err := readCompose(file)
	if err != nil {
		t.Fatal(err)
	}
	st := newFleetState()
	st.Desired["worker"], st.High["worker"] = 4, 4
	if err := a.saveFleetState(cfg, st); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, fmt.Appendf(nil, body, 2), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.dispatch(t.Context(), []string{"compose", "--file", file, "--dry-run", "scale", "worker=2"}); err != nil {
		t.Fatal(err)
	}
	for _, slot := range []string{"worker-3", "worker-4"} {
		if !strings.Contains(out.String(), slot+"\twould rm") {
			t.Errorf("%s keeps running above the desired count:\n%s", slot, out)
		}
	}
	if strings.Contains(out.String(), "worker-1") || strings.Contains(out.String(), "worker-2") {
		t.Errorf("scale touches desired replicas:\n%s", out)
	}
}

func TestManifestZeroReplicasStartsNothing(t *testing.T) {
	body := "services:\n  worker:\n    backend: ssh\n    host: localhost\n    profile: bench\n"
	for replicas, want := range map[string]int{"": 1, "    replicas: 0\n": 0, "    replicas: 1\n": 1, "    replicas: 3\n": 3} {
		a, out, file := slotFixture(t, body+replicas)
		if err := a.dispatch(t.Context(), []string{"compose", "--file", file, "config"}); err != nil {
			t.Fatal(err)
		}
		if got := strings.Count(out.String(), "would run"); got != want {
			t.Errorf("%q plans %d launches, want %d", replicas, got, want)
		}
	}
}

// Launch inputs can change or go away while sessions run. Collecting and removing them needs neither.
func TestRunningServicesIgnoreLocalLaunchFiles(t *testing.T) {
	setup := filepath.Join(t.TempDir(), "setup.sh")
	digest := strings.Repeat("0", 64)
	for name, extra := range map[string]string{
		"setup":        fmt.Sprintf("    setup: [%q]\n", setup),
		"lock":         fmt.Sprintf("    lock: {%q: %q}\n", setup, digest),
		"profile_lock": fmt.Sprintf("    profile_lock: %q\n", digest),
	} {
		t.Run(name, func(t *testing.T) {
			a, out, file := slotFixture(t, "services:\n  worker:\n    backend: ssh\n    host: localhost\n    profile: bench\n"+extra, "worker")
			for _, op := range []string{"down", "logs", "wait", "ps", "restart"} {
				out.Reset()
				if err := a.dispatch(t.Context(), []string{"compose", "--file", file, "--dry-run", op}); err != nil || !strings.Contains(out.String(), "worker\twould") {
					t.Errorf("%s: %q, %v", op, out, err)
				}
			}
			for _, op := range []string{"config", "up"} {
				if err := a.dispatch(t.Context(), []string{"compose", "--file", file, "--dry-run", op}); err == nil {
					t.Errorf("%s accepted a bad %s", op, name)
				}
			}
		})
	}
}

func TestReconcileWatchOutlastsProjectLock(t *testing.T) {
	a, out, file := slotFixture(t, "services:\n  worker:\n    backend: ssh\n    host: localhost\n    profile: bench\n    reconcile: true\npools:\n  worker:\n    max: 0\n")
	warnings := &bytes.Buffer{}
	a.Err = warnings
	cfg, err := readCompose(file)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := a.lockFleet(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.dispatch(t.Context(), []string{"reconcile", "--file", file, "--yes"}); err == nil || !strings.Contains(err.Error(), "lock Compose project") {
		t.Fatalf("one pass on a locked project: %v", err)
	}
	passes := 0
	a.Sleep = func(context.Context, time.Duration) error {
		if passes++; passes == 1 {
			if !strings.Contains(warnings.String(), "lock Compose project") {
				t.Errorf("skipped a pass without a warning: %q", warnings)
			}
			unlock()
			return nil
		}
		return context.Canceled
	}
	if err := a.reconcile(t.Context(), []string{"--file", file, "--yes", "--watch"}); !errors.Is(err, context.Canceled) || passes != 2 {
		t.Fatalf("watch ended after %d passes: %v\n%s", passes, err, out)
	}
}

// A slot can become active again without a scale, for example when its pool minimum is raised. The worker
// launched there is the one a later scale-down removes, and the one watch syncs to.
func TestScaleRemovesWorkerLaunchedAfterRetirement(t *testing.T) {
	body := "services:\n  worker:\n    backend: ssh\n    host: localhost\n    profile: bench\npools:\n  worker:\n    min: %d\n"
	a, out, file := slotFixture(t, fmt.Sprintf(body, 2), "worker", "worker-2")
	cfg, err := readCompose(file)
	if err != nil {
		t.Fatal(err)
	}
	st := newFleetState()
	st.Desired["worker"], st.High["worker"] = 1, 2
	st.Retire["worker-2"] = "20261222-100000" // removed by an earlier scale to 1
	if err := a.saveFleetState(cfg, st); err != nil {
		t.Fatal(err)
	}
	targets, err := a.composeWatchTargets(cfg, "worker")
	if err != nil || len(targets) != 2 {
		t.Errorf("watch syncs to %d of 2 active workers, %v", len(targets), err)
	}
	if err := os.WriteFile(file, fmt.Appendf(nil, body, 1), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.dispatch(t.Context(), []string{"compose", "--file", file, "--dry-run", "scale", "worker=1"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "worker-2\twould rm") {
		t.Errorf("worker-2 keeps running above the desired count:\n%s", out)
	}
}

// Slots that a scale-down emptied do not count toward the replica limit.
func TestReplicaLimitCountsActiveSlots(t *testing.T) {
	a, out, file := slotFixture(t, "services:\n  a:\n    backend: ssh\n    host: localhost\n    profile: bench\n  b:\n    backend: ssh\n    host: localhost\n    profile: bench\n")
	cfg, err := readCompose(file)
	if err != nil {
		t.Fatal(err)
	}
	st := newFleetState()
	st.Desired["a"], st.High["a"] = 0, 200
	if err := a.saveFleetState(cfg, st); err != nil {
		t.Fatal(err)
	}
	scale := func(n int) error {
		out.Reset()
		return a.dispatch(t.Context(), []string{"compose", "--file", file, "--dry-run", "scale", fmt.Sprintf("b=%d", n)})
	}
	if err := scale(100); err != nil || strings.Count(out.String(), "would run") != 100 {
		t.Errorf("100 replicas beside an emptied service: %v", err)
	}
	st.Desired["a"] = 200
	if err := a.saveFleetState(cfg, st); err != nil {
		t.Fatal(err)
	}
	if err := scale(100); err == nil {
		t.Error("planned 300 replicas")
	}
}
