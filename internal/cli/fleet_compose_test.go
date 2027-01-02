package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func TestComposeScaleLimitsAndTemplates(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sortie.yaml")
	body := "services:\n  worker:\n    backend: ssh\n    host: localhost\n    profile: bench\n    replicas: 2\n" +
		"pools:\n  worker:\n    min: 0\n    max: 3\n" +
		"provisioning:\n  max_per_pass: 1\n  max_sessions: 3\n  max_parallel: 2\n"
	if err := os.WriteFile(p, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	a := &App{Store: session.Store{Dir: filepath.Join(dir, "state")}, Out: &out}
	run := func(args ...string) string {
		t.Helper()
		out.Reset()
		if err := a.dispatch(t.Context(), append([]string{"compose", "--file", p}, args...)); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	got := run("--dry-run", "scale", "worker=3")
	if strings.Count(got, "held: provisioning limit") != 2 || !strings.Contains(got, "worker-1") {
		t.Fatalf("budget preview: %q", got)
	}
	if _, err := os.Stat(a.Store.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preview created state: %v", err)
	}
	if err := a.dispatch(t.Context(), []string{"compose", "--file", p, "--dry-run", "scale", "worker=4"}); !errors.As(err, new(usageError)) {
		t.Fatalf("max bound: %v", err)
	}
	run("--yes", "scale", "worker=0")
	if got = run("config"); got != "" {
		t.Fatalf("zero target: %q", got)
	}
	run("template", "save", "workers")
	out.Reset()
	if err := a.dispatch(t.Context(), []string{"compose", "template", "ls"}); err != nil || !strings.Contains(out.String(), "workers") {
		t.Fatalf("template list: %q, %v", out.String(), err)
	}
	if err := a.dispatch(t.Context(), []string{"compose", "--file", p, "template", "save", "workers"}); err == nil {
		t.Fatal("overwrote saved template")
	}
	out.Reset()
	if err := a.dispatch(t.Context(), []string{"compose", "--template", "workers", "config"}); err != nil || !strings.Contains(out.String(), "worker-2") {
		t.Fatalf("template config: %v, %q", err, out.String())
	}
}

func TestComposeLifecycleSetupHealthRestartAndIdle(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("runs Linux launch scripts")
	}
	f := newFixture(t)
	work := t.TempDir()
	t.Chdir(work)
	files := map[string]string{
		"tmux":    "#!/bin/sh\ncase $1 in new-session) shift; while [ $# -gt 2 ]; do case $1 in -d) shift ;; -s|-x|-y) shift 2 ;; *) exit 2 ;; esac; done; exec \"$@\" ;; esac\nexit 1\n",
		"prep.sh": "printf ready > \"$HOME/compose-ready\"\n",
		"job.sh":  "#!/bin/sh\necho ran >> \"$HOME/compose-runs\"\n",
		"sortie.yaml": "services:\n  worker:\n    backend: ssh\n    host: tester@" + f.s.Addr + "\n    profile: ./job.sh\n" +
			"    profile_name: queue-worker\n    reconcile: true\n    setup: [./prep.sh]\n    healthcheck:\n      command: 'test -f \"$HOME/compose-ready\"'\n      timeout: 1m\n" +
			"pools:\n  worker:\n    min: 0\n    max: 2\n    idle_after: 1m\n",
	}
	for name, body := range files {
		if err := os.WriteFile(name, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", work+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SHELL", "/bin/true")
	now := time.Now()
	f.app.Now = func() time.Time { return now }
	for _, args := range [][]string{
		{"compose", "up"}, {"compose", "--yes", "scale", "worker=2"}, {"compose", "--yes", "scale", "worker=1"},
		{"compose", "--yes", "restart", "worker"}, {"reconcile", "--yes"},
	} {
		if err := f.run(args...); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, f.err)
		}
	}
	s, err := f.app.Store.Named("worker")
	if err != nil || s == nil {
		t.Fatalf("worker: %v, %v", s, err)
	}
	if s.Profile != "custom" || s.ProfileName() != "queue-worker" {
		t.Fatalf("worker profile %q, shown as %q", s.Profile, s.ProfileName())
	}
	if extra, err := f.app.Store.Named("worker-2"); err != nil || extra != nil {
		t.Fatalf("scaled-down worker: %v, %v", extra, err)
	}
	now = now.Add(time.Minute)
	f.out.Reset()
	if err := f.run("reconcile", "--dry-run"); err != nil || !strings.Contains(f.out.String(), "scale to zero") || !f.app.Store.Exists(s.ID) {
		t.Fatalf("idle preview: %v %q", err, f.out.String())
	}
	if err := f.run("reconcile", "--yes"); err != nil || f.app.Store.Exists(s.ID) {
		t.Fatalf("idle apply: %v\n%s", err, f.err)
	}
	f.out.Reset()
	if err := f.run("compose", "events"); err != nil || !strings.Contains(f.out.String(), "restart") || !strings.Contains(f.out.String(), "removed") {
		t.Fatalf("events: %v %q", err, f.out.String())
	}
	// Ensure the next event changes directory mtime even on coarse clocks.
	old := now.Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(f.app.Store.Dir, "events"), old, old); err != nil {
		t.Fatal(err)
	}
	polls := 0
	f.app.Sleep = func(context.Context, time.Duration) error {
		polls++
		if polls == 1 {
			f.app.record(s, "follow-test", nil)
			return nil
		}
		return context.Canceled
	}
	f.out.Reset()
	cfg, err := readCompose("sortie.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.app.composeEvents(t.Context(), cfg, true, false); !errors.Is(err, context.Canceled) ||
		strings.Count(f.out.String(), "follow-test") != 1 || strings.Count(f.out.String(), " restart") != 1 {
		t.Fatalf("follow: %v %q", err, f.out.String())
	}
}
