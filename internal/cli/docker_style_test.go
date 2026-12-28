package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

// twoWorkers saves two bench sessions, worker-1 and worker-2, whose workloads exited with status 0.
func twoWorkers(t *testing.T) (*App, []*session.Session, *bytes.Buffer) {
	t.Helper()
	a, s, out := streamCmdFixture(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	var all []*session.Session
	for _, n := range []string{"1", "2"} {
		c := *s
		c.ID, c.Name, c.Profile = "1207-15000"+n, "worker-"+n, "bench"
		if err := a.Store.SaveNew(&c); err != nil {
			t.Fatal(err)
		}
		dir := qSessionDir(&c)
		if err := a.streamCmd(t.Context(), &c, "mkdir -p "+dir+" && cd "+dir+" && echo 0 >exit-code && echo log >run.log"); err != nil {
			t.Fatal(err)
		}
		all = append(all, &c)
	}
	out.Reset()
	return a, all, out
}

func TestRemoveSeveral(t *testing.T) {
	a, all, out := twoWorkers(t)
	one, two := all[0], all[1]
	if err := a.dispatch(t.Context(), []string{"rm", one.ID, ""}); !errors.As(err, new(usageError)) || !a.Store.Exists(one.ID) {
		t.Fatalf("rm with an empty ID = %v", err)
	}
	note := &bytes.Buffer{}
	a.Err = note
	if err := a.dispatch(t.Context(), []string{"rm", one.Name, two.ID, "--dry-run"}); err != nil || out.String() != one.ID+"\n"+two.ID+"\n" || !strings.HasPrefix(note.String(), "Dry run.") || !a.Store.Exists(one.ID) {
		t.Fatalf("dry run %q, %q: %v", out, note, err)
	}
	out.Reset()
	// The name and the ID of one session are one target, and a missing name does not stop the rest.
	err := a.dispatch(t.Context(), []string{"rm", one.Name, "absent", one.ID, two.ID, "-f"})
	if !errors.As(err, new(session.NotFoundError)) || !strings.Contains(err.Error(), "absent") {
		t.Fatalf("rm = %v, want absent not found", err)
	}
	if out.String() != one.ID+"\n"+two.ID+"\n" || a.Store.Exists(one.ID) || a.Store.Exists(two.ID) {
		t.Fatalf("removed %q", out)
	}
}

func TestStopSeveral(t *testing.T) {
	a, all, out := twoWorkers(t)
	want := all[1].ID + "\n" + all[0].ID + "\n"
	if err := a.dispatch(t.Context(), []string{"stop", all[1].Name, all[0].Name}); err != nil || out.String() != want {
		t.Fatalf("stop %q: %v", out, err)
	}
	out.Reset()
	if err := a.dispatch(t.Context(), []string{"-o", "json", "stop", all[1].Name, "absent"}); !errors.As(err, new(session.NotFoundError)) {
		t.Fatalf("stop = %v", err)
	}
	var doc struct {
		Results []struct{ ID, Action string }
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil || len(doc.Results) != 1 || doc.Results[0].ID != all[1].ID || doc.Results[0].Action != "stop" {
		t.Fatalf("stop JSON %s: %v", out, err)
	}
}

func TestListFormatAndCombinedFlags(t *testing.T) {
	a, all, out := twoWorkers(t)
	for args, want := range map[string]string{
		"ps -aq --sort name":                             all[0].ID + "\n" + all[1].ID + "\n",
		"ps --sort name --format {{.Name}}:{{.Profile}}": "worker-1:bench\nworker-2:bench\n",
		"ps -f name=worker-1 --format [{{.Repo}}]":       "[]\n",
		"ps -f name=absent --format {{.ID}}":             "",
		"logs worker-1 --follow=false -n 1":              "log\n",
	} {
		out.Reset()
		if err := a.dispatch(t.Context(), strings.Fields(args)); err != nil || out.String() != want {
			t.Errorf("%s: %q, %v, want %q", args, out, err, want)
		}
	}
	out.Reset()
	if err := a.dispatch(t.Context(), []string{"ps"}); err != nil || strings.Contains(out.String(), "@") || !strings.Contains(out.String(), "bench") {
		t.Errorf("ps table %v:\n%s", err, out)
	}
	for _, args := range []string{"ps --format json", "ps -q --format {{.ID}}", "ps --format {{.ID", "ps --format {{.Bogus}}", "ps -aZ"} {
		if err := a.dispatch(t.Context(), strings.Fields(args)); !errors.As(err, new(usageError)) {
			t.Errorf("%s = %v, want a usage error", args, err)
		}
	}
	if err := a.dispatch(t.Context(), []string{"exec", "-it", "worker-1", "true"}); err == nil || !strings.Contains(err.Error(), "terminal") {
		t.Errorf("exec -it without a terminal = %v", err)
	}
	if err := a.dispatch(t.Context(), []string{"exec", "-i", "worker-1", "true"}); err != nil && err != exitCode(0) {
		t.Errorf("exec -i = %v", err)
	}
}

func TestSplitShortFlags(t *testing.T) {
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Bool("a", false, "")
	fs.Bool("q", false, "")
	fs.String("n", "", "")
	fs.String("name", "", "")
	for in, want := range map[string]string{
		"-aq":           "-a -q",
		"-aqn 5 -qa":    "-a -q -n 5 -q -a",
		"-na":           "-n a", // -n takes a value, so the rest is it
		"-n -aq":        "-n -aq",
		"-name -aq -aq": "-name -aq -a -q",
		"x -aq":         "x -aq",
		"-- -aq":        "-- -aq",
		"--aq":          "--aq",
		"-aq=1":         "-aq=1",
	} {
		if got := splitShortFlags(fs, strings.Fields(in)); !slices.Equal(got, strings.Fields(want)) {
			t.Errorf("%s -> %q, want %q", in, got, want)
		}
	}
}

func TestCommonMistakesNameTheFix(t *testing.T) {
	a := &App{Out: io.Discard, Err: io.Discard, Store: session.Store{Dir: t.TempDir()}}
	t.Chdir(t.TempDir())
	for args, want := range map[string]string{
		"kill x":               "use sortie stop",
		"delete x":             "use sortie rm",
		"shell":                "use sortie run shell",
		"run benhc":            `did you mean "bench"`,
		"run --rm shell":       "shell profile runs none",
		"compose bogus":        "rolling-update",
		"compose":              "rolling-update",
		"batch":                "--label",
		"compose --dry-run up": "sortie compose init",
	} {
		if err := a.dispatch(t.Context(), strings.Fields(args)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s = %v, want %q", args, err, want)
		}
	}
	if f, err := parseRunFlags([]string{"-it", "-e", "PATH", "k0s", "-it"}); err != nil || !slices.Equal(f.gauntlet, []string{"-it"}) || len(f.env) != 1 {
		t.Errorf("run -it: %+v, %v", f, err)
	}
}

// A launch that never connects has nothing to clean up: it fails at once for an unknown host name
// and leaves no session behind.
func TestUnreachedLaunchLeavesNoSession(t *testing.T) {
	a, s, out := streamCmdFixture(t)
	stderr := &bytes.Buffer{}
	a.Err = stderr
	for _, tc := range []struct {
		host, want string
		flags      []string
	}{
		{"no-such-host.invalid", "no such host", nil},
		{"127.0.0.1:1", "machine unreachable", []string{"--connect-attempts=1"}},
	} {
		err := a.dispatch(t.Context(), append(append([]string{"run", "--backend=ssh", "--host=" + tc.host}, tc.flags...), "-d", "bench"))
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "cleanup incomplete") {
			t.Errorf("%s: %v", tc.host, err)
		}
		if all, err := a.Store.List(); err != nil || len(all) != 0 {
			t.Errorf("%s left %d sessions, %v", tc.host, len(all), err)
		}
	}
	out.Reset()
	if err := a.dispatch(t.Context(), []string{"run", "--backend=ssh", "--host=tester@" + s.Addr, "-d", "--name=box", "shell"}); err != nil {
		t.Fatal(err)
	}
	all, err := a.Store.List()
	if err != nil || len(all) != 1 || out.String() != all[0].ID+"\n" || !strings.Contains(stderr.String(), "sortie ssh box") {
		t.Errorf("run -d printed %q and %q: %v", out, stderr, err)
	}
}

func TestReportSeparatesJoinedErrors(t *testing.T) {
	joined := errors.Join(errors.New("session a: x\ny"), errors.New("session b: z"))
	for json, want := range map[bool]string{
		false: "sortie: session a: x y\nsortie: session b: z\n",
		true:  `{"error":{"kind":"internal","message":"session a: x y; session b: z"}}` + "\n",
	} {
		var stderr bytes.Buffer
		a := &App{Out: io.Discard, Err: &stderr, json: json}
		if code := a.exit(t.Context(), joined, nil); code != 1 || stderr.String() != want {
			t.Errorf("json=%t: exit %d, %q, want %q", json, code, stderr.String(), want)
		}
	}
}

func TestAgeText(t *testing.T) {
	for in, want := range map[time.Duration]string{
		0: "<1m", 12 * time.Minute: "12m", 3 * time.Hour: "3h0m", 24 * time.Hour: "1d0h", 227*time.Hour + 55*time.Minute: "9d11h",
	} {
		if got := ageText(in); got != want {
			t.Errorf("ageText(%s) = %q, want %q", in, got, want)
		}
	}
}

// Names work wherever an ID does, and options may follow the operands.
func TestNamesAndOptionOrder(t *testing.T) {
	a, all, out := twoWorkers(t)
	stderr := &bytes.Buffer{}
	a.Err = stderr
	a.record(all[0], "started", nil)
	a.record(all[1], "started", nil)
	for _, args := range []string{"history worker-1 --since 1h", "events worker-1 -f=false"} {
		out.Reset()
		if err := a.dispatch(t.Context(), strings.Fields(args)); err != nil || !strings.Contains(out.String(), all[0].ID) || strings.Contains(out.String(), all[1].ID) {
			t.Errorf("%s: %q, %v", args, out, err)
		}
	}
	for args, want := range map[string]string{
		"journal worker-1":                        "no pending operations",
		"batch rm --label none=x --dry-run":       "no matching sessions",
		"archive prune --older-than 1h --dry-run": "no matching archives",
	} {
		out.Reset()
		stderr.Reset()
		if err := a.dispatch(t.Context(), strings.Fields(args)); err != nil || out.Len() != 0 || !strings.Contains(stderr.String(), want) {
			t.Errorf("%s: stdout %q, stderr %q, %v", args, out, stderr, err)
		}
	}
	// A removed session's records stay readable by its numeric ID.
	if err := a.dispatch(t.Context(), []string{"rm", "worker-1"}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := a.dispatch(t.Context(), []string{"history", all[0].ID}); err != nil || !strings.Contains(out.String(), "started") {
		t.Errorf("history after rm: %q, %v", out, err)
	}
}

func TestComposeOptionsAfterAction(t *testing.T) {
	a := &App{Out: &bytes.Buffer{}, Err: io.Discard, Store: session.Store{Dir: t.TempDir()}}
	file := filepath.Join(t.TempDir(), "fleet.yaml")
	if err := os.WriteFile(file, []byte("services:\n  web: {backend: ssh, host: box, profile: bench}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"-f", file, "--dry-run", "up"}, {"up", "-d", "-f", file, "--dry-run"}} {
		out := a.Out.(*bytes.Buffer)
		out.Reset()
		if err := a.dispatch(t.Context(), append([]string{"compose"}, args...)); err != nil || !strings.Contains(out.String(), "would run ssh bench") {
			t.Errorf("compose %q: %q, %v", args, out, err)
		}
	}
	for _, args := range []string{"compose down -d", "compose up --parallel 99", "compose up web"} {
		if err := a.dispatch(t.Context(), strings.Fields(args)); !errors.As(err, new(usageError)) {
			t.Errorf("%s = %v, want a usage error", args, err)
		}
	}
}

func TestPruneNeedsYesWithoutDryRun(t *testing.T) {
	a := &App{Out: io.Discard, Err: io.Discard}
	for args, want := range map[string]bool{"": false, "--dry-run": false, "-y": true, "--yes": true, "--yes --dry-run": false} {
		if got, help, err := a.pruneConfirmed("cache prune", strings.Fields(args)); help || err != nil || got != want {
			t.Errorf("%q = %t, %t, %v, want %t", args, got, help, err, want)
		}
	}
	if _, _, err := a.pruneConfirmed("cache prune", []string{"--dry-run=false"}); !errors.As(err, new(usageError)) {
		t.Errorf("--dry-run=false without --yes = %v, want usage error", err)
	}
}

func TestHelpAnywhereAndFlagErrors(t *testing.T) {
	a := &App{Out: &bytes.Buffer{}, Err: io.Discard, Store: session.Store{Dir: t.TempDir()}}
	for _, args := range []string{"rename a --help", "events --since 1h --help", "compose up --help", "status x -h", "cache prune --help"} {
		out := a.Out.(*bytes.Buffer)
		out.Reset()
		if err := a.dispatch(t.Context(), strings.Fields(args)); err != nil || !strings.Contains(out.String(), "Usage: sortie "+strings.Fields(args)[0]) {
			t.Errorf("%s: %q, %v", args, out, err)
		}
	}
	for args, want := range map[string]string{
		"logs --tial 5":       "unknown flag --tial; did you mean --tail? (see sortie logs --help)",
		"logs -Z":             "unknown flag -Z (see sortie logs --help)",
		"wait --interval":     "--interval needs a value (see sortie wait --help)",
		"wait --interval abc": `--interval expects a duration; use units such as 30m, 12h or 7d (see sortie wait --help)`,
		"run --nam x bench":   "unknown flag; did you mean --name? (see sortie run --help)",
	} {
		if err := a.dispatch(t.Context(), strings.Fields(args)); !errors.As(err, new(usageError)) || err.Error() != want {
			t.Errorf("%s = %v, want %s", args, err, want)
		}
	}
}
