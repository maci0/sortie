package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	if err := a.reconcilePass(t.Context(), cfg, newFleetState(), []job{j}, 1, true); err != nil || !strings.Contains(out.String(), "replace with "+next.run.name+" (exited 7)") {
		t.Fatalf("replacement preview: %v %q", err, out.String())
	}
	st := newFleetState()
	st.Attempts[j.run.name] = 3
	out.Reset()
	if err := a.reconcilePass(t.Context(), cfg, st, []job{j}, 1, true); err != nil || !strings.Contains(out.String(), "held: replacement limit") {
		t.Fatalf("replacement budget: %v %q", err, out.String())
	}

	inFlight := &session.Session{ID: "1207-160000", Name: next.run.name, Labels: next.run.labels, Backend: "ssh", Profile: "bench"}
	if err := a.Store.SaveNew(inFlight); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := a.reconcilePass(t.Context(), cfg, newFleetState(), []job{j}, 1, true); err != nil || !strings.Contains(out.String(), "held: worker state unconfirmed") || strings.Contains(out.String(), "replace") {
		t.Fatalf("in-flight preview: %v %q", err, out.String())
	}
	if !a.Store.Exists(old.ID) {
		t.Fatal("predecessor removed")
	}
	if got := composeSessionJob(j, inFlight).downloads[0].local; got != "results."+inFlight.ID {
		t.Fatalf("replacement would collect to %q", got)
	}
}
