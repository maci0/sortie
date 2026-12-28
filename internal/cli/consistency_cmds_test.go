package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/github"
	"github.com/maci0/sortie/internal/session"
	"gopkg.in/yaml.v3"
)

func emptyApp(t *testing.T) (a *App, out, stderr *bytes.Buffer) {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Chdir(t.TempDir())
	out, stderr = &bytes.Buffer{}, &bytes.Buffer{}
	return &App{Out: out, Err: stderr, Store: session.Store{Dir: t.TempDir()}}, out, stderr
}

func TestCommandUsageErrorsNameTheProblem(t *testing.T) {
	a, _, _ := emptyApp(t)
	if err := a.Store.SaveNew(&session.Session{ID: "1207-150000", Name: "worker", Backend: "ssh", Profile: "bench", Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for args, want := range map[string]string{
		"keepalive worker --interval 0s": "--interval expects a positive duration",
		"inspect --format json worker":   "for JSON use sortie -o json inspect",
		"ps --format json":               "for JSON use sortie -o json ps",
		"ls --format json":               "for JSON use sortie -o json ls",
		"ls --bogus":                     "see sortie ls --help",
		"list --bogus":                   "see sortie list --help",
		"ps foo":                         "ps takes no arguments",
		"ls foo":                         "ls takes no arguments",
		"ls --format {{":                 "ls --format:",
		"cp ./a worker:/b --bogus":       "unknown flag --bogus",
		"cp ./a worker:/b -r --resume":   "cannot be combined with -r",
		"cp ./a -r":                      "SOURCE and DEST",
		"pull worker":                    "Gauntlet checkout",
		"diff worker":                    "Gauntlet checkout",
		"config view --file x.yaml":      "--file only applies to config without validate or view",
		"config --bogus":                 "unknown flag --bogus",
	} {
		err := a.dispatch(t.Context(), strings.Fields(args))
		if !errors.As(err, new(usageError)) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s = %v, want a usage error with %q", args, err, want)
		}
	}
}

func TestConfigFileSpellings(t *testing.T) {
	a, out, _ := emptyApp(t)
	file := filepath.Join(t.TempDir(), "fleet.yaml")
	if err := os.WriteFile(file, []byte("services:\n  web: {backend: ssh, host: box, profile: bench}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--file", file}, {"--file=" + file}, {"-f", file}} {
		out.Reset()
		if err := a.dispatch(t.Context(), append([]string{"config"}, args...)); err != nil || !strings.Contains(out.String(), "bench") {
			t.Errorf("config %q: %q, %v", args, out, err)
		}
	}
}

func TestWaitTimeoutKind(t *testing.T) {
	a, all, out := twoWorkers(t)
	s := all[0]
	if err := a.streamCmd(t.Context(), s, "rm "+qSessionDir(s)+"/exit-code"); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	stderr := &bytes.Buffer{}
	a.Err = stderr
	args := []string{"-o", "json", "wait", s.Name, "--interval=10ms", "--timeout=300ms"}
	if code := a.exit(t.Context(), a.dispatch(t.Context(), args), nil); code != 124 || out.Len() != 0 ||
		!strings.Contains(stderr.String(), `"kind":"timeout"`) || !strings.Contains(stderr.String(), s.ID+" after 300ms") {
		t.Errorf("wait --timeout: exit %d, stdout %q, stderr %q", code, out, stderr)
	}
	// An outer deadline or a cancel is not --timeout.
	args[len(args)-1] = "--timeout=1m"
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if kind, _ := errorKindOf(a.dispatch(ctx, args)); kind != kindInternal {
		t.Errorf("outer deadline kind = %s", kind)
	}
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	fakeSleep(t, a, func(ctx context.Context, _ time.Duration) error { cancel(); return ctx.Err() })
	if kind, code := errorKindOf(a.dispatch(ctx, args)); kind != kindInterrupted || code != 130 {
		t.Errorf("cancelled wait = %s, %d", kind, code)
	}
	if !slices.Contains(schemaFor(t, "wait").Errors, kindTimeout) {
		t.Error("wait schema does not declare the timeout kind")
	}
}

// Timers stand still while the computer sleeps. A timeout that passed meanwhile applies when it wakes.
func TestWaitTimeoutPassesDuringSleep(t *testing.T) {
	a, all, _ := twoWorkers(t)
	s := all[0]
	if err := a.streamCmd(t.Context(), s, "rm "+qSessionDir(s)+"/exit-code"); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var slept time.Duration
	polls := 0
	a.Now = func() time.Time { return asleep(t, time.Now(), slept) }
	a.Sleep = func(ctx context.Context, _ time.Duration) error {
		slept = 2 * time.Hour
		if polls++; polls == 5 {
			cancel()
		}
		return ctx.Err()
	}
	err := a.wait(ctx, []string{s.ID, "--timeout=1h"})
	if kind, code := errorKindOf(err); kind != kindTimeout || code != 124 || polls != 1 || !strings.Contains(err.Error(), "gave up waiting for session "+s.ID+" after 1h0m0s") {
		t.Errorf("wait = %v (%s, %d) after %d polls", err, kind, code, polls)
	}
}

func TestEmptyListingsUseStderr(t *testing.T) {
	a, out, stderr := emptyApp(t)
	for args, want := range map[string]string{
		"ls":                       "no sessions\n",
		"ls -q":                    "",
		"ls -q -f status=running":  "",
		"ls --format {{.ID}}":      "no sessions\n",
		"prune":                    "no archived, cancelled or expired Grok sessions to prune\n",
		"prune --dry-run":          "no archived, cancelled or expired Grok sessions to prune\n",
		"cache ls":                 "no cached releases\n",
		"cache prune":              "no cached releases\n",
		"system prune":             "no cached releases\n",
		"system prune --yes":       "no cached releases\n",
		"-o json ls":               "",
		"-o json prune --dry-run":  "",
		"-o json system prune":     "",
		"-o json ls -f name=other": "",
	} {
		out.Reset()
		stderr.Reset()
		err := a.dispatch(t.Context(), strings.Fields(args))
		if err != nil || stderr.String() != want || !strings.HasPrefix(args, "-o json") && out.Len() != 0 {
			t.Errorf("%s: stdout %q, stderr %q, %v", args, out, stderr, err)
		}
		a.json = false
	}

	// Sessions that exist but do not match.
	if err := a.Store.SaveNew(&session.Session{ID: "1207-150000", Backend: "ssh", Transport: session.TransportSSH, Addr: "127.0.0.1:1", User: "u", Profile: "bench", Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
	old := prunable
	t.Cleanup(func() { prunable = old })
	prunable = func(context.Context, backend.Backend, *session.Session) (bool, error) { return false, nil }
	for args, want := range map[string]string{
		"ls -f status=running": "no matching sessions\n",
		"prune --dry-run":      "1 other session kept",
	} {
		out.Reset()
		stderr.Reset()
		if err := a.dispatch(t.Context(), strings.Fields(args)); err != nil || out.Len() != 0 || !strings.Contains(stderr.String(), want) {
			t.Errorf("%s: stdout %q, stderr %q, %v", args, out, stderr, err)
		}
	}

	// A preview that lists something still says how to confirm it.
	dir, err := cacheDir()
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "releases", github.Gauntlet.Repo, "v1.2.3", github.Gauntlet.Binary("v1.2.3"))
	if err := os.MkdirAll(filepath.Dir(binary), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"cache", "system"} {
		out.Reset()
		stderr.Reset()
		if err := a.dispatch(t.Context(), []string{cmd, "prune"}); err != nil || !strings.HasPrefix(out.String(), "Dry run.") || !strings.Contains(out.String(), "v1.2.3") || stderr.Len() != 0 {
			t.Errorf("%s prune: stdout %q, stderr %q, %v", cmd, out, stderr, err)
		}
	}
}

func TestSavedLogs(t *testing.T) {
	a, out, _ := emptyApp(t)
	s := &session.Session{ID: "1207-150000", Name: "worker", Backend: "ssh", Profile: "bench", Created: time.Now()}
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	if err := a.dispatch(t.Context(), []string{"logs", "--saved", s.Name}); err == nil || err.Error() != "no saved log for "+s.ID+"; use sortie logs "+s.ID {
		t.Errorf("missing saved log = %v", err)
	}
	if err := a.dispatch(t.Context(), []string{"nomad", "logs"}); err == nil || err.Error() != "no Nomad server log; run sortie nomad start" {
		t.Errorf("missing Nomad log = %v", err)
	}
	logs := filepath.Join(a.Store.Dir, "logs")
	if err := os.MkdirAll(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logs, s.ID+".log"), []byte("one\ntwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for args, want := range map[string]string{"logs --saved worker": "one\ntwo\n", "logs worker --saved -n 1": "two\n"} {
		out.Reset()
		if err := a.dispatch(t.Context(), strings.Fields(args)); err != nil || out.String() != want {
			t.Errorf("%s: %q, %v", args, out, err)
		}
	}
}

func TestCopyOptionsAfterPaths(t *testing.T) {
	requireSyncTools(t)
	a, s, _ := streamCmdFixture(t)
	s.Name, s.Profile = "worker", "bench"
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "src")
	if err := os.MkdirAll(src, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.dispatch(t.Context(), []string{"cp", src, "worker:~/one", "-r"}); err != nil {
		t.Fatal(err)
	}
	if err := a.dispatch(t.Context(), []string{"cp", "--recursive", src, "worker:~/two"}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"export", "worker", filepath.Join(t.TempDir(), "none")}, {"archive", "save", "worker"}} {
		if err := a.dispatch(t.Context(), args); err == nil || err.Error() != "session "+s.ID+" has no artifacts" {
			t.Errorf("%q without artifacts: %v", args, err)
		}
	}
	if err := a.streamCmd(t.Context(), s, "test -f one/f && test -f two/f && mkdir -p "+qSessionDir(s)+" && cp -R one "+qSessionDir(s)+"/artifacts"); err != nil {
		t.Fatal(err)
	}
	// A destination that looks like a flag stays a path after --.
	t.Chdir(t.TempDir())
	if err := a.dispatch(t.Context(), []string{"export", "--", "worker", "-out"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join("-out", "f")); err != nil {
		t.Error(err)
	}
}

func TestStatusWithoutRepo(t *testing.T) {
	for repo, want := range map[string]string{"": "backend  ssh\nmachine  running\n", "o/r": "backend  ssh\nrepo     o/r@main\nmachine  running\n"} {
		out := &bytes.Buffer{}
		s := &session.Session{ID: "1207-150000", Backend: "ssh", Repo: repo}
		if repo != "" {
			s.Branch = "main"
		}
		if err := (&App{Out: out}).printStatus(s, statusOutput{Machine: "running"}); err != nil || !strings.Contains(out.String(), want) {
			t.Errorf("status %q: %v, want %q", out, err, want)
		}
	}
}

func TestHelpStatesDefaults(t *testing.T) {
	a, out, _ := emptyApp(t)
	for cmd, wants := range map[string][]string{
		"rm":      {"[--dry-run]", "Without an ID"},
		"events":  {"--follow", "default true"},
		"history": {"ID or name"},
		"cp":      {"-r, --recursive"},
		"sync":    {"'~/src'"},
		"wait":    {"exit status 124"},
	} {
		out.Reset()
		if err := a.dispatch(t.Context(), []string{cmd, "--help"}); err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%s --help lacks %q:\n%s", cmd, want, out)
			}
		}
	}
}

func TestConfigErrorsNameLines(t *testing.T) {
	for data, want := range map[string]string{
		"defaults:\n  backend: ssh\n  secretfield: hunter2\n": " (line 3)",
		"secretfield: 1\ndefaults: {}\nhunter2: 1\n":          " (lines 1, 3)",
		"defaults: {}\ncontexts:\n\tsecretfield: hunter2\n":   " (line ",
		"null\n":                          "known fields",
		"defaults: {}\n---\ndefaults: {}": "known fields",
	} {
		_, _, err := loadSortieConfig(contextConfigFile(t, data))
		if !errors.As(err, new(usageError)) || !strings.Contains(err.Error(), want) ||
			strings.Contains(err.Error(), "secretfield") || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%q = %v, want %q", data, err, want)
		}
		if want == "known fields" && strings.Contains(err.Error(), "(line") {
			t.Errorf("%q = %v, want no line", data, err)
		}
	}
	many := &yaml.TypeError{Errors: []string{"line 1: a", "line 1: b", "line 2: a", "line 3: a", "line 4: a", "line 5: a", "line 6: a"}}
	if got := yamlErrorLines(many); got != " (lines 1, 2, 3, 4, 5)" {
		t.Errorf("many errors = %q", got)
	}
	if got := yamlErrorLines(nil) + yamlErrorLines(errors.New("other")); got != "" {
		t.Errorf("no line = %q", got)
	}
}

func TestArchivePruneConfirmation(t *testing.T) {
	a, s, out := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	if err := a.streamCmd(t.Context(), s, "mkdir -p "+qSessionDir(s)+"/artifacts && echo x > "+qSessionDir(s)+"/artifacts/f"); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	a.Now = func() time.Time { return now }
	if err := a.dispatch(t.Context(), []string{"archive", "save", s.ID}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(48 * time.Hour)
	for _, step := range []struct {
		flags string
		left  int
	}{{"--yes --dry-run", 1}, {"-y --dry-run", 1}, {"-y", 0}} {
		out.Reset()
		args := append([]string{"-o", "json", "archive", "prune", "--older-than=1h"}, strings.Fields(step.flags)...)
		if err := a.dispatch(t.Context(), args); err != nil {
			t.Fatal(err)
		}
		var doc struct {
			DryRun bool `json:"dry_run"`
			Items  []archiveItem
		}
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil || len(doc.Items) != 1 || doc.DryRun != (step.left == 1) {
			t.Fatalf("%s: %s, %v", step.flags, out, err)
		}
		if left, err := filepath.Glob(filepath.Join(a.Store.Dir, "archive", "*.tar")); err != nil || len(left) != step.left {
			t.Errorf("%s left %q, %v, want %d", step.flags, left, err, step.left)
		}
	}
}
