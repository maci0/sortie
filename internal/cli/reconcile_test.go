package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func TestReconcilePreviewAndWatchGate(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sortie.yaml")
	if err := os.WriteFile(p, []byte("services:\n  worker:\n    backend: ssh\n    host: localhost\n    profile: bench\n    replicas: 2\n    reconcile: true\n  other:\n    profile: bench\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	a := &App{Store: session.Store{Dir: filepath.Join(dir, "state")}, Out: &out}
	args := []string{"reconcile", "--file", p}
	if err := a.dispatch(t.Context(), args); err != nil || strings.Count(out.String(), "create missing worker") != 2 || strings.Contains(out.String(), "other") {
		t.Fatalf("preview: %v %q", err, out.String())
	}
	if _, err := os.Stat(a.Store.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preview created state: %v", err)
	}
	if err := a.dispatch(t.Context(), append(args, "--watch")); !errors.As(err, new(usageError)) {
		t.Fatalf("watch without consent: %v", err)
	}
}

func TestReconcileTracksReplacementWithoutRemovingPredecessor(t *testing.T) {
	a, old, out := streamCmdFixture(t)
	j := job{run: runFlags{name: "worker", labels: []string{"compose=test", "compose-slot=worker"}, profile: "bench", backend: "ssh", host: "localhost"}, reconcile: true,
		downloads: []transfer{{local: "results", remote: "artifacts"}}, service: "worker", index: 1}
	cfg := composeSpec{Services: map[string]service{"worker": {}}, project: "compose=test", Provisioning: provisionPolicy{MaxSessions: 10, MaxPerPass: 10, MaxParallel: 1}}
	old.Name, old.Profile, old.Labels = j.run.name, j.run.profile, j.run.labels[:1]
	if err := a.Store.SaveNew(old); err != nil {
		t.Fatal(err)
	}
	if err := a.streamCmd(t.Context(), old, "mkdir -p "+qSessionDir(old)+" && echo 7 > "+qSessionDir(old)+"/exit-code"); err != nil {
		t.Fatal(err)
	}
	next := replacement(j, old)
	out.Reset()
	if err := a.reconcilePassWith(t.Context(), cfg, newFleetState(), []job{j}, 1, true, nil); err != nil || !strings.Contains(out.String(), "replace with "+next.run.name+" (exited 7)") {
		t.Fatalf("replacement preview: %v %q", err, out.String())
	}
	st := newFleetState()
	st.Attempts[j.run.name] = 3
	out.Reset()
	if err := a.reconcilePassWith(t.Context(), cfg, st, []job{j}, 1, true, nil); err != nil || !strings.Contains(out.String(), "held: replacement limit") {
		t.Fatalf("replacement budget: %v %q", err, out.String())
	}

	inFlight := &session.Session{ID: "1207-160000", Name: next.run.name, Labels: next.run.labels, Backend: "ssh", Profile: "bench"}
	if err := a.Store.SaveNew(inFlight); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := a.reconcilePassWith(t.Context(), cfg, newFleetState(), []job{j}, 1, true, nil); err != nil || !strings.Contains(out.String(), "held: worker state unconfirmed") || strings.Contains(out.String(), "replace") {
		t.Fatalf("in-flight preview: %v %q", err, out.String())
	}
	if !a.Store.Exists(old.ID) {
		t.Fatal("predecessor removed")
	}
	if got := composeSessionJob(j, inFlight).downloads[0].local; got != "results."+inFlight.ID {
		t.Fatalf("replacement would collect to %q", got)
	}
}

// chainFixture saves the generations of slot worker, oldest first, each replacing the one before it. The
// last one has exited with status 7.
func chainFixture(t *testing.T, n int) (*App, composeSpec, job, []*session.Session, *bytes.Buffer) {
	t.Helper()
	a, base, out := streamCmdFixture(t)
	j := job{run: runFlags{name: "worker", labels: []string{"compose=test", "compose-slot=worker"}, profile: "bench", backend: "ssh", host: "localhost"},
		reconcile: true, service: "worker", index: 1}
	cfg := composeSpec{Services: map[string]service{"worker": {}}, project: "compose=test", Provisioning: provisionPolicy{MaxSessions: 10, MaxPerPass: 10, MaxParallel: 1}}
	var chain []*session.Session
	for i := range n {
		s := *base
		s.ID, s.Name, s.Labels, s.Profile = fmt.Sprintf("20261223-10000%d", i), j.run.name, j.run.labels, j.run.profile
		if i > 0 {
			next := replacement(j, chain[i-1])
			s.Name, s.Labels = next.run.name, next.run.labels
		}
		if err := a.Store.SaveNew(&s); err != nil {
			t.Fatal(err)
		}
		if err := a.streamCmd(t.Context(), &s, "mkdir -p "+qSessionDir(&s)+" && echo 7 > "+qSessionDir(&s)+"/exit-code"); err != nil {
			t.Fatal(err)
		}
		chain = append(chain, &s)
	}
	return a, cfg, j, chain, out
}

// Removing one retained predecessor must not bring an older one back beside the current worker.
func TestReplacementRetiresOlderGenerations(t *testing.T) {
	a, cfg, j, chain, out := chainFixture(t, 2)
	st := newFleetState()
	// The launch fails on this host, after the pass has recorded what it replaces.
	if err := a.reconcilePassWith(t.Context(), cfg, st, []job{j}, 1, false, nil); err == nil {
		t.Fatalf("launch without a profile script host: %s", out)
	}
	saved, err := a.readFleetState(cfg)
	if err != nil {
		t.Fatal(err)
	}
	next := *chain[1]
	r := replacement(j, chain[1])
	next.ID, next.Name, next.Labels = "20261223-100009", r.run.name, r.run.labels
	if err := a.Store.SaveNew(&next); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.Remove(chain[1].ID); err != nil {
		t.Fatal(err)
	}
	all, err := a.Store.List()
	if err != nil {
		t.Fatal(err)
	}
	if head, ambiguous := reconcileHead(j, saved.current(all)); ambiguous || head == nil || head.ID != next.ID {
		t.Fatalf("current worker after removing its predecessor: %+v, conflicting = %v", head, ambiguous)
	}
}

func TestRollingUpdateLeavesReplacementBudget(t *testing.T) {
	a, cfg, j, chain, out := chainFixture(t, 1)
	one := 1
	cfg.Pools = map[string]poolPolicy{"worker": {MaxReplacements: &one}}
	rolled := *chain[0]
	r := rollingJob(j, chain[0].ID)
	rolled.ID, rolled.Name, rolled.Labels = "20261223-100009", r.run.name, append(slices.Clone(r.run.labels), "compose-replaces="+chain[0].ID)
	if err := a.Store.SaveNew(&rolled); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.Remove(chain[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := a.streamCmd(t.Context(), &rolled, "mkdir -p "+qSessionDir(&rolled)+" && echo 7 > "+qSessionDir(&rolled)+"/exit-code"); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := a.reconcilePassWith(t.Context(), cfg, newFleetState(), []job{j}, 1, true, nil); err != nil || !strings.Contains(out.String(), "replace with") {
		t.Fatalf("rolled worker with an unused budget: %v, %s", err, out)
	}
}

func TestIdleRemovalResumes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		phase   operationPhase // of an earlier removal
		remote  string         // run in the session directory
		removed bool
	}{
		{"finished", "", "echo 0 > exit-code", true},
		{"failed", "", "echo 7 > exit-code", false},
		{"no exit code", "", "true", false},
		{"wiped, then disconnected", opCleaning, `rm -rf "$PWD"`, true},
		{"wiped, release failed", opDrained, `rm -rf "$PWD"`, true},
		{"restarted after a failed removal", opCleaning, "echo 7 > exit-code", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, s, _ := streamCmdFixture(t)
			s.Name, s.Profile = "worker", "bench"
			if err := a.Store.SaveNew(s); err != nil {
				t.Fatal(err)
			}
			if err := a.streamCmd(t.Context(), s, "mkdir -p "+qSessionDir(s)+" && cd "+qSessionDir(s)+" && "+tc.remote); err != nil {
				t.Fatal(err)
			}
			if tc.phase != "" {
				op, _, err := a.lockOperation(s.ID)
				if err != nil {
					t.Fatal(err)
				}
				err = op.mark(s, tc.phase)
				op.unlock()
				if err != nil {
					t.Fatal(err)
				}
			}
			err := a.executeJob(t.Context(), job{id: s.ID}, "idle-rm", nil)
			if removed := !a.Store.Exists(s.ID); removed != tc.removed || (err == nil) != tc.removed {
				t.Fatalf("removed = %v, want %v: %v", removed, tc.removed, err)
			}
		})
	}
}

func TestReconcileWatchReusesConnectionAndChannel(t *testing.T) {
	f := newFixture(t)
	if err := os.Remove(filepath.Join(f.remoteD, "exit-code")); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir := t.TempDir()
	p := filepath.Join(dir, "sortie.yaml")
	if err := os.WriteFile(p, []byte("services:\n  worker:\n    backend: ssh\n    host: "+f.s.Addr+"\n    profile: bench\n    reconcile: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := readCompose(p)
	if err != nil {
		t.Fatal(err)
	}
	f.s.Name, f.s.Profile, f.s.Labels = "worker", "bench", []string{cfg.project, "compose-slot=worker"}
	f.s.Base, f.s.Workdir, f.s.Repo, f.s.Branch, f.s.Dir = "", "", "", "", ""
	if err := f.app.Store.Save(f.s); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	passes := 0
	f.app.Sleep = func(ctx context.Context, _ time.Duration) error {
		passes++
		if passes == 2 {
			cancel()
		}
		return ctx.Err()
	}
	f.app.Out = &bytes.Buffer{}
	beforeConns := f.srv.Conns()
	beforeCmds := len(f.srv.Commands())
	err = f.app.reconcile(ctx, []string{"--file", p, "--yes", "--watch", "--interval", "1s"})
	if !errors.Is(err, context.Canceled) || passes != 2 {
		t.Fatalf("reconcile --watch = %v after %d passes", err, passes)
	}
	if got := f.srv.Conns() - beforeConns; got != 1 {
		t.Errorf("connections = %d, want 1", got)
	}
	if got := len(f.srv.Commands()) - beforeCmds; got != 1 {
		t.Errorf("commands = %d, want 1", got)
	}
}
