package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
)

func TestExperimentalAgyFeatureFlag(t *testing.T) {
	t.Setenv("SORTIE_BACKEND", "")
	t.Setenv("SORTIE_EXPERIMENTAL_AGY", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	// Disabled by default and for explicit false values.
	for _, val := range []string{"", "0", "false", "off"} {
		t.Setenv("SORTIE_EXPERIMENTAL_AGY", val)
		if _, err := parseRunFlags([]string{"--backend=agy", "shell"}); err == nil || !strings.Contains(err.Error(), "SORTIE_EXPERIMENTAL_AGY=1") {
			t.Errorf("SORTIE_EXPERIMENTAL_AGY=%q parseRunFlags: err=%v, want experimental gate", val, err)
		}
	}

	// Invalid flag value fails with a usage error.
	t.Setenv("SORTIE_EXPERIMENTAL_AGY", "maybe")
	if _, err := parseRunFlags([]string{"--backend=agy", "shell"}); err == nil || !strings.Contains(err.Error(), "SORTIE_EXPERIMENTAL_AGY expects") {
		t.Errorf("invalid flag value: err=%v", err)
	}

	// Doctor, prepare, and compose up refuse agy without the flag.
	t.Setenv("SORTIE_EXPERIMENTAL_AGY", "")
	var out, errBuf bytes.Buffer
	app := &App{Out: &out, Err: &errBuf, Store: session.Store{Dir: t.TempDir()}}
	if err := app.doctor(t.Context(), []string{"--backend=agy", "--profile=shell"}); err == nil || !strings.Contains(err.Error(), "SORTIE_EXPERIMENTAL_AGY=1") {
		t.Errorf("doctor --backend=agy without flag: err=%v", err)
	}
	if _, err := app.prepare(t.Context(), runFlags{backend: "agy", profile: remote.ProfileShell}); err == nil || !strings.Contains(err.Error(), "SORTIE_EXPERIMENTAL_AGY=1") {
		t.Errorf("prepare agy without flag: err=%v", err)
	}

	manifest := filepath.Join(t.TempDir(), "sortie.yaml")
	if err := os.WriteFile(manifest, []byte("services:\n  w:\n    backend: agy\n    profile: shell\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := app.compose(t.Context(), []string{"-f", manifest, "up", "--dry-run"}); err == nil || !strings.Contains(err.Error(), "SORTIE_EXPERIMENTAL_AGY=1") {
		t.Errorf("compose up agy without flag: err=%v", err)
	}
	// Existing compose read/down actions still load manifests mentioning agy without the flag.
	out.Reset()
	if err := app.compose(t.Context(), []string{"-f", manifest, "ps"}); err != nil {
		t.Errorf("compose ps with agy manifest without flag failed: %v", err)
	}

	// Existing saved agy sessions stay inspectable/removable without the flag.
	if _, err := backendFor(&session.Session{ID: "20261226-150000", Backend: "agy", Profile: "shell"}); err != nil {
		t.Errorf("backendFor existing agy session failed without flag: %v", err)
	}

	// doctor --all omits Antigravity checks unless opted in.
	noGhStub(t)
	out.Reset()
	_ = app.doctor(t.Context(), []string{"--all", "--backend=grok", "--profile=shell"})
	if strings.Contains(out.String(), "Antigravity CLI (agy)") {
		t.Errorf("doctor --all included agy checks without flag:\n%s", out.String())
	}

	// help backend agy documents the experimental status and opt-in env var.
	out.Reset()
	if err := app.topicHelp("backend", "agy"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Experimental") || !strings.Contains(out.String(), "SORTIE_EXPERIMENTAL_AGY=1") {
		t.Errorf("help backend agy = %q", out.String())
	}

	// Opting in with 1 or true enables agy parsing and doctor --all checks.
	for _, val := range []string{"1", "true"} {
		t.Setenv("SORTIE_EXPERIMENTAL_AGY", val)
		f, err := parseRunFlags([]string{"--backend=agy", "shell"})
		if err != nil || f.backend != "agy" {
			t.Errorf("SORTIE_EXPERIMENTAL_AGY=%q parseRunFlags: f=%+v err=%v", val, f, err)
		}
	}
	out.Reset()
	_ = app.doctor(t.Context(), []string{"--all", "--backend=grok", "--profile=shell"})
	if !strings.Contains(out.String(), "Antigravity CLI (agy)") {
		t.Errorf("doctor --all missed agy checks with flag enabled:\n%s", out.String())
	}
}
