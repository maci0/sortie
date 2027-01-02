package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func TestRound4MuxAndAgentFlagScoping(t *testing.T) {
	a, _, _ := emptyApp(t)
	for line, want := range map[string]string{
		"mux start --idle=0s":           "--idle expects a positive duration (see sortie mux --help)",
		"mux start --idle=-5s":          "--idle expects a positive duration (see sortie mux --help)",
		"mux status --foreground=false": "--foreground belongs to mux start (see sortie mux --help)",
		"mux status --idle=5m":          "--idle belongs to mux start (see sortie mux --help)",
		"mux stop --idle=5m":            "--idle belongs to mux start (see sortie mux --help)",
		"mux stop --foreground=false":   "--foreground belongs to mux start (see sortie mux --help)",
		"mux --idle=5m start":           "--idle belongs to mux start; put it after start (see sortie mux --help)",
		"mux --foreground start":        "--foreground belongs to mux start; put it after start (see sortie mux --help)",
		"agent status --force":          "--force belongs to agent stop (see sortie agent --help)",
		"agent status --limit 0":        "--limit belongs to agent events or metrics (see sortie agent --help)",
		"agent events --force":          "--force belongs to agent stop (see sortie agent --help)",
		"agent metrics --force":         "--force belongs to agent stop (see sortie agent --help)",
		"agent stop --limit 5":          "--limit belongs to agent events or metrics (see sortie agent --help)",
		"agent --force stop":            "--force belongs to agent stop; put it after stop (see sortie agent --help)",
		"agent --limit 5 events":        "--limit belongs to agent events or metrics; put it after events (see sortie agent --help)",
	} {
		err := a.dispatch(t.Context(), strings.Fields(line))
		if !errors.As(err, new(usageError)) || err.Error() != want {
			t.Errorf("%s = %v, want %q", line, err, want)
		}
	}
}

func TestRound4SubcommandAndEnumSuggestions(t *testing.T) {
	a, _, _ := fleetCLI(t, previewManifest)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	for line, want := range map[string]string{
		"run --backend=grk shell":                `did you mean "grok"?`,
		"run --rendezvous=tailct shell":          `did you mean "tailcat"?`,
		"run --restart=on-failur shell":          `did you mean "on-failure"?`,
		"run --pull=neverr --image=alpine bench": `did you mean "never"?`,
		"ls --sort=creatd":                       `did you mean "created"?`,
		"ls --filter=backnd=ssh":                 `did you mean "backend"?`,
		"ls --filter=status=runnng":              `did you mean "running"?`,
		"help backend grk":                       `did you mean "grok"?`,
		"help profile shel":                      `did you mean "shell"?`,
		"help rendezvous tailct":                 `did you mean "tailcat"?`,
		"compose dow":                            `did you mean "down"?`,
		"compose template sav":                   `did you mean "save"?`,
		"compose scale we=2":                     `did you mean "web"?`,
		"compose restart we":                     `did you mean "web"?`,
		"compose rolling-update we":              `did you mean "web"?`,
		"compose watch we . sub":                 `did you mean "web"?`,
		"batch -l a=1 stp":                       `did you mean "stop"?`,
		"agent stat":                             `did you mean "status"?`,
		"mux stat":                               `did you mean "start"?`,
		"system prun":                            `did you mean "prune"?`,
		"archive sav":                            `did you mean "save"?`,
		"cache prun":                             `did you mean "prune"?`,
		"nomad stat":                             `did you mean "start"?`,
		"node dran":                              `did you mean "drain"?`,
		"job log":                                `did you mean "logs"?`,
		"context shw":                            `did you mean "show"?`,
		"config validat":                         `did you mean "validate"?`,
		"supervisor stat":                        `did you mean "start"?`,
		"session expor":                          `did you mean "export"?`,
		"artifacts pul":                          `did you mean "pull"?`,
		"skill instal":                           `did you mean "install"?`,
		"completion zhs":                         `did you mean "zsh"?`,
		"completion profils":                     `did you mean "profiles"?`,
	} {
		wantUsage(t, a, line, want)
	}
	// Non-matching tokens never echo user input and never suggest unrelated 4-letter words.
	for _, line := range []string{
		"compose SecretTokenXYZ",
		"batch -l a=1 SecretTokenXYZ",
		"archive SecretTokenXYZ",
		"help profile SecretTokenXYZ",
		"agent SecretTokenXYZ",
		"mux SecretTokenXYZ",
	} {
		err := a.dispatch(t.Context(), strings.Fields(line))
		if !errors.As(err, new(usageError)) || strings.Contains(err.Error(), "SecretTokenXYZ") || strings.Contains(err.Error(), "did you mean") {
			t.Errorf("%s = %v, want plain usage error without echo or guess", line, err)
		}
	}
}

func TestRound4HelpSubcommandParity(t *testing.T) {
	a, out, errb := emptyApp(t)
	for _, pair := range [][2]string{
		{"compose", "init"},
		{"compose", "watch"},
		{"compose", "rolling-update"},
		{"compose", "template"},
		{"archive", "prune"},
		{"mux", "start"},
		{"agent", "stop"},
	} {
		out.Reset()
		errb.Reset()
		if err := a.dispatch(t.Context(), []string{pair[0], pair[1], "--help"}); err != nil {
			t.Fatalf("%v --help: %v", pair, err)
		}
		want := out.String()
		out.Reset()
		errb.Reset()
		if err := a.dispatch(t.Context(), []string{"help", pair[0], pair[1]}); err != nil {
			t.Fatalf("help %v: %v", pair, err)
		}
		if out.String() != want || errb.Len() != 0 {
			t.Errorf("help %v differed from %v --help", pair, pair)
		}
	}
}

func TestRound4Completions(t *testing.T) {
	t.Setenv("SORTIE_EXPERIMENTAL_AGY", "")
	a := completionCLI(t)
	if err := a.Store.Save(&session.Session{
		ID: "1207-155553", Name: "worker", Backend: "ssh", Transport: session.TransportSSH,
		Addr: "127.0.0.1:22", User: "u", Profile: "bench",
		Labels: []string{"env=dev", "role=gpu"}, Created: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	tplDir := filepath.Join(a.Store.Dir, "templates")
	if err := os.MkdirAll(tplDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tplDir, "prod.yaml"), []byte("services: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		words, prefix string
		want          []string
	}{
		{"", "-", []string{"--help", "--output", "--version", "-h", "-o", "-v"}},
		{"run --backend", "", []string{"grok", "provider", "runpod", "ssh"}},
		{"doctor --backend", "", []string{"grok", "provider", "runpod", "ssh"}},
		{"help backend", "", []string{"agy", "grok", "provider", "runpod", "ssh"}},
		{"help compose", "in", []string{"init"}},
		{"agent status", "-", nil},
		{"agent events", "-", []string{"--limit"}},
		{"agent metrics", "-", []string{"--limit"}},
		{"agent stop", "-", []string{"--force"}},
		{"mux start", "-", []string{"--foreground", "--idle"}},
		{"mux status", "-", nil},
		{"mux stop", "-", nil},
		{"service install", "-", []string{"--git-login", "--interval"}},
		{"service run", "-", []string{"--git-login", "--interval", "--log"}},
		{"service run web", "w", []string{"worker"}},
		{"service status", "-", nil},
		{"service status", "w", nil},
		{"ls --filter", "", []string{"backend=", "label=", "name=", "profile=", "status="}},
		{"ls -f", "backend=s", []string{"backend=ssh"}},
		{"ls", "--filter=status=r", []string{"--filter=status=refused", "--filter=status=running"}},
		{"ps -f", "profile=c", []string{"profile=code-server", "profile=custom"}},
		{"ls -f", "name=", []string{"name=worker"}},
		{"ls -f", "label=r", []string{"label=role=gpu"}},
		{"batch -l", "", []string{"env=dev", "role=gpu"}},
		{"compose --template", "", []string{"prod"}},
		{"reconcile --template", "p", []string{"prod"}},
	} {
		got, err := a.completionCandidates(tc.prefix, strings.Fields(tc.words))
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%q %q = %q, %v; want %q", tc.words, tc.prefix, got, err, tc.want)
		}
	}

	// With SORTIE_EXPERIMENTAL_AGY=1, agy appears in --backend completion.
	t.Setenv("SORTIE_EXPERIMENTAL_AGY", "1")
	got, err := a.completionCandidates("", []string{"run", "--backend"})
	if err != nil || !slices.Equal(got, []string{"agy", "grok", "provider", "runpod", "ssh"}) {
		t.Errorf("run --backend with agy enabled = %q, %v", got, err)
	}
}

func TestRound4ContextNoHoldSchemaAndText(t *testing.T) {
	contextConfigFile(t, `
defaults:
  backend: grok
  no_hold: true
contexts:
  fast:
    backend: grok
    no_hold: true
  box:
    backend: ssh
    host: u@box
`)
	var out bytes.Buffer
	a := &App{Out: &out, Err: &bytes.Buffer{}}
	if err := a.dispatch(t.Context(), []string{"-o", "json", "context", "show", "fast"}); err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if got, want := keys(doc), fieldNames(schemaFor(t, "context").OutputFields); !slices.Equal(got, want) {
		t.Errorf("context JSON fields %v, schema declares %v", got, want)
	}
	if string(doc["no_hold"]) != "true" {
		t.Errorf("fast no_hold = %s, want true", doc["no_hold"])
	}
	// Non-grok context clears no_hold to null.
	out.Reset()
	if err := a.dispatch(t.Context(), []string{"-o", "json", "context", "show", "box"}); err != nil {
		t.Fatal(err)
	}
	doc = nil
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if string(doc["no_hold"]) != "null" {
		t.Errorf("ssh context no_hold = %s, want null", doc["no_hold"])
	}
	// Text mode prints no-hold when set on a Grok context.
	out.Reset()
	a.json = false
	if err := a.dispatch(t.Context(), []string{"context", "show", "fast"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "no-hold  true\n") {
		t.Errorf("context show fast text = %q, want no-hold  true", out.String())
	}
	// SORTIE_NO_HOLD=off disables config no_hold.
	t.Setenv("SORTIE_NO_HOLD", "off")
	f, err := parseRunFlags([]string{"shell"})
	if err != nil || f.noHold {
		t.Errorf("SORTIE_NO_HOLD=off: noHold=%t, err=%v", f.noHold, err)
	}
}

func TestRound4HelpLayoutAndWidth(t *testing.T) {
	if !strings.Contains(usage, "SORTIE_NO_HOLD") {
		t.Error("top-level usage omits SORTIE_NO_HOLD")
	}
	a, out, _ := emptyApp(t)
	checkHelp := func(args ...string) {
		t.Helper()
		out.Reset()
		if err := a.dispatch(t.Context(), append(args, "--help")); err != nil {
			t.Fatalf("%v --help: %v", args, err)
		}
		for i, line := range strings.Split(out.String(), "\n") {
			if line != strings.TrimRight(line, " \t") {
				t.Errorf("%v --help line %d has trailing whitespace", args, i+1)
			}
			if len(line) > 110 && !strings.HasPrefix(line, "Usage: ") {
				t.Errorf("%v --help line %d has %d columns: %s", args, i+1, len(line), line)
			}
		}
	}
	for _, c := range schemaCommands {
		if c.Name == "help" {
			continue
		}
		checkHelp(c.Name)
	}
	for _, sub := range []string{"init", "watch", "rolling-update", "template"} {
		checkHelp("compose", sub)
	}
}

func TestUpgradeAlias(t *testing.T) {
	a, out, errb := emptyApp(t)
	for _, args := range [][]string{{"upgrade", "--help"}, {"upgrade", "-h"}, {"help", "upgrade"}} {
		out.Reset()
		errb.Reset()
		if err := a.dispatch(t.Context(), args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if !strings.Contains(out.String(), "Usage: sortie upgrade [--check]") || errb.Len() != 0 {
			t.Errorf("%v: stdout=%q stderr=%q", args, out, errb)
		}
	}
	wantUsage(t, a, "upgrade extra", "upgrade takes no arguments (see sortie upgrade --help)")
	wantUsage(t, a, "upgrade --bogus", "unknown flag --bogus (see sortie upgrade --help)")
	out.Reset()
	if err := a.dispatch(t.Context(), []string{"schema", "upgrade"}); err != nil || !strings.Contains(out.String(), `"name":"update"`) {
		t.Errorf("schema upgrade: %q, %v", out, err)
	}
	if got, err := a.completionCandidates("-", []string{"upgrade"}); err != nil || !slices.Equal(got, []string{"--check", "-c"}) {
		t.Errorf("upgrade completion = %q, %v", got, err)
	}
	if got, err := a.completionCandidates("upgr", nil); err != nil || !slices.Equal(got, []string{"upgrade"}) {
		t.Errorf("top-level upgrade completion = %q, %v", got, err)
	}
}
