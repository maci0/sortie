package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestComposeRollingReadiness(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("runs Linux launch scripts")
	}
	f := newFixture(t)
	now := time.Now()
	f.app.Now = func() time.Time { return now }
	work := t.TempDir()
	t.Chdir(work)
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("tmux", "#!/bin/sh\ncase $1 in new-session) shift; while [ $# -gt 2 ]; do case $1 in -d) shift ;; -s|-x|-y) shift 2 ;; *) exit 2 ;; esac; done; exec \"$@\" ;; esac\nexit 1\n")
	write("worker.sh", "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", work+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SHELL", "/bin/true")
	manifest := func(label, check string, cap int) {
		limit := "1m"
		if check == "false" {
			limit = "250ms" // only this check runs until its limit
		}
		write("sortie.yaml", fmt.Sprintf("services:\n  worker:\n    backend: ssh\n    host: tester@%s\n    profile: ./worker.sh\n    profile_name: queue\n    replicas: 2\n    labels: {rolling: %q}\n    healthcheck:\n      command: %q\n      interval: 20ms\n      timeout: %s\nprovisioning:\n  max_sessions: %d\n", f.srv.Addr, label, check, limit, cap))
	}
	manifest("true", "true", 3)
	if err := f.run("compose", "up"); err != nil {
		t.Fatalf("compose up: %v\n%s", err, f.err)
	}
	first, err := f.app.Store.Named("worker-1")
	if err != nil || first == nil {
		t.Fatalf("first predecessor: %v, %v", first, err)
	}
	second, err := f.app.Store.Named("worker-2")
	if err != nil || second == nil {
		t.Fatalf("second predecessor: %v, %v", second, err)
	}
	run := func(want string, args ...string) {
		t.Helper()
		f.out.Reset()
		f.err.Reset()
		err := f.app.dispatch(t.Context(), append(append([]string{"compose", "rolling-update"}, args...), "worker"))
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Fatalf("rolling %v: %v\n%s\n%s", args, err, f.out, f.err)
		}
	}
	manifest("false", "true", 3)
	run("requires a script service", "--yes")
	manifest("true", "true", 2)
	run("one spare session", "--yes")
	manifest("true", "false", 3)
	before := f.srv.Conns()
	run("")
	if !strings.Contains(f.out.String(), "check readiness") {
		t.Fatalf("preview: %s", f.out)
	}
	run("", "--yes", "--dry-run")
	if f.srv.Conns() != before {
		t.Fatal("preview contacted the host")
	}
	run("operations failed", "--yes")
	if !strings.Contains(f.out.String(), "readiness failed") || !f.app.Store.Exists(first.ID) || !f.app.Store.Exists(second.ID) {
		t.Fatalf("failed readiness affected predecessors: %s", f.out)
	}
	// Each readiness check sees its predecessor. The second sees the first already removed.
	manifest("true", fmt.Sprintf("first=\"$HOME/.sortie/%s\"; second=\"$HOME/.sortie/%s\"; test -d \"$second\"; if [ -f \"$HOME/roll-checked\" ]; then test ! -e \"$first\"; else test -d \"$first\" && touch \"$HOME/roll-checked\"; fi", first.ID, second.ID), 3)
	body, err := os.ReadFile("sortie.yaml")
	if err != nil {
		t.Fatal(err)
	}
	write("sortie.yaml", strings.Replace(string(body), "    replicas: 2", "    replicas: 2\n    restart: on-failure", 1))
	oldExe := monitorExe
	t.Cleanup(func() { monitorExe = oldExe })
	monitorExe = func() (string, error) { return exec.LookPath("true") }
	run("", "--yes")
	if strings.Count(f.out.String(), "replacement ready, removed predecessor") != 2 || f.app.Store.Exists(first.ID) || f.app.Store.Exists(second.ID) {
		t.Fatalf("rolling update: %s", f.out)
	}
	run("")
	if strings.Count(f.out.String(), "check readiness") != 2 {
		t.Fatalf("replacement slots: %s", f.out)
	}
	current, err := f.app.Store.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range current {
		if !slices.Contains(s.Labels, "rolling=true") {
			continue
		}
		if _, err := os.Stat(filepath.Join(f.app.Store.Dir, "supervisor", s.ID)); err != nil {
			t.Fatalf("replacement %s has no restart monitor: %v", s.ID, err)
		}
	}
	if err := os.Mkdir("result.txt", 0700); err != nil {
		t.Fatal(err)
	}
	for _, old := range current {
		if slices.Contains(old.Labels, "compose-slot=worker-1") {
			write(filepath.Join("result.txt", "worker-1."+old.ID), "unverified result")
		}
	}
	manifest("true", "true", 4)
	if body, err = os.ReadFile("sortie.yaml"); err != nil {
		t.Fatal(err)
	}
	write("sortie.yaml", strings.Replace(string(body), "    replicas: 2", "    replicas: 2\n    download: [result.txt:./result.txt]", 1))
	run("operations failed", "--yes")
	for _, old := range current {
		if !f.app.Store.Exists(old.ID) {
			t.Fatalf("lost predecessor %s without a collection receipt", old.ID)
		}
	}
	if !strings.Contains(f.out.String(), "collect all declared downloads") {
		t.Fatalf("removal failure: %s", f.out)
	}
	run("resolve the retained predecessor", "--yes")
}

// The replacement can be removed as soon as its launch ends. Its record must not come back, and the
// predecessor stays.
func TestRollingUpdateKeepsPredecessorOfRemovedReplacement(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("runs Linux launch scripts")
	}
	f := newFixture(t)
	now := time.Now()
	f.app.Now = func() time.Time { return now }
	work := t.TempDir()
	t.Chdir(work)
	for name, body := range map[string]string{
		"tmux":        "#!/bin/sh\ncase $1 in new-session) shift; while [ $# -gt 2 ]; do case $1 in -d) shift ;; -s|-x|-y) shift 2 ;; *) exit 2 ;; esac; done; exec \"$@\" ;; esac\nexit 1\n",
		"worker.sh":   "#!/bin/sh\nexit 0\n",
		"sortie.yaml": fmt.Sprintf("services:\n  worker:\n    backend: ssh\n    host: tester@%s\n    profile: ./worker.sh\n    profile_name: queue\n    restart: on-failure\n    labels: {rolling: \"true\"}\n    healthcheck: {command: \"true\"}\n", f.srv.Addr),
	} {
		if err := os.WriteFile(name, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", work+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SHELL", "/bin/true")
	oldExe := monitorExe
	t.Cleanup(func() { monitorExe = oldExe })
	monitorExe = func() (string, error) { return exec.LookPath("true") }
	if err := f.run("compose", "up"); err != nil {
		t.Fatalf("compose up: %v\n%s", err, f.err)
	}
	old, err := f.app.Store.Named("worker")
	if err != nil || old == nil {
		t.Fatalf("predecessor: %v, %v", old, err)
	}
	var removed string
	monitorExe = func() (string, error) { // called between the launch and the replacement record
		all, err := f.app.Store.List()
		for _, s := range all {
			if strings.HasPrefix(s.Name, rollingPrefix) {
				removed = s.ID
				err = errors.Join(err, f.app.remove(t.Context(), []string{s.ID}))
			}
		}
		if err != nil {
			t.Error(err)
		}
		return exec.LookPath("true")
	}
	if err := f.run("compose", "rolling-update", "--yes", "worker"); err == nil {
		t.Error("rolling update succeeded without its replacement")
	}
	if removed == "" || f.app.Store.Exists(removed) {
		t.Errorf("record of the removed replacement %q came back", removed)
	}
	if !f.app.Store.Exists(old.ID) {
		t.Error("predecessor removed without a replacement")
	}
}
