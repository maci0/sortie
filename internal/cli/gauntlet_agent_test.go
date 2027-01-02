package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestGauntletWorker(t *testing.T) {
	want := []string{"review", "--agents", "agy:gemini-4-neon", "--once", "--quota-stop-pct", "85", "-r", "project"}
	f, err := parseRunFlags([]string{"--gauntlet-agent=agy", "gauntlet", "review", "-r", "project"})
	if err != nil || !slices.Equal(f.gauntlet, want) {
		t.Fatalf("run: %v %v", f.gauntlet, err)
	}
	path := filepath.Join(t.TempDir(), "Sortiefile")
	if err := os.WriteFile(path, []byte("services:\n  audit:\n    profile: gauntlet\n    gauntlet_agent: agy\n    args: [review, -r, project]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	jobs, err := manifest(path)
	if err != nil || len(jobs) != 1 || !slices.Equal(jobs[0].run.gauntlet, want) {
		t.Fatalf("manifest: %v %v", jobs, err)
	}
	for _, bad := range []string{"--gauntlet-agent=unknown gauntlet", "--gauntlet-agent=agy shell", "--gauntlet-agent=agy -e TOKEN gauntlet", "--gauntlet-agent=agy gauntlet runs", "--gauntlet-agent=agy gauntlet review --agents=other", "--gauntlet-agent=agy gauntlet --quota-stop-pct=0", "--gauntlet-agent=agy gauntlet -n 0"} {
		if _, err := parseRunFlags(strings.Fields(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, args := range [][]string{{"gauntlet", "review", "-n", "3"}, {"--gauntlet-agent=microagent", "gauntlet", "review", "-n", "3"}} {
		if f, err := parseRunFlags(args); err != nil || !slices.Equal(f.gauntlet, []string{"review", "-n", "3"}) {
			t.Fatalf("microagent: %v %v", f.gauntlet, err)
		}
	}
}

func TestAgyHandoff(t *testing.T) {
	for _, tc := range []struct {
		ready, cancel, confirmed, want bool
		calls                          string
	}{
		{true, false, false, true, "s"}, {false, true, false, false, "sl"}, {false, false, false, false, "sls"}, {false, false, true, true, "sls"},
	} {
		calls := ""
		secret := errors.New("sensitive login output")
		err := handoffAgy(func() error {
			calls += "s"
			if tc.ready || tc.confirmed && calls == "sls" {
				return nil
			}
			return secret
		}, func() error {
			calls += "l"
			if tc.cancel {
				return secret
			}
			return nil
		})
		if calls != tc.calls || (err == nil) != tc.want || err != nil && strings.Contains(err.Error(), "sensitive") {
			t.Errorf("%+v: %s %v", tc, calls, err)
		}
	}
}

func TestAgyWorkerProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("worker uses bash")
	}
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("agy", `case "$*" in
 "usage --help") echo --json >&2;;
 "login --help") echo --status --no-browser >&2;;
 *) exit 1;;
 esac`)
	probe := func() error { return exec.CommandContext(t.Context(), "bash", "-c", installAgy, "bash", dir).Run() }
	write("gauntlet", "echo old")
	if probe() == nil {
		t.Fatal("accepted a release without quota support")
	}
	write("gauntlet", "echo --quota-stop-pct >&2")
	if probe() == nil {
		t.Fatal("accepted a guard that permits dispatch without quota data")
	}
	write("gauntlet", "echo --quota-stop-pct fail closed >&2")
	if err := probe(); err != nil {
		t.Fatal(err)
	}
	write("agy", "echo old")
	if probe() == nil {
		t.Fatal("accepted a worker without login support")
	}
}
