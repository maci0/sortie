package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

func TestManifestProfileName(t *testing.T) {
	dir := t.TempDir()
	script, config := filepath.Join(dir, "job.sh"), filepath.Join(dir, "sortie.yaml")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ profile, name, errorText string }{
		{script, "brute", ""},
		{script, "bench", "is a built-in profile"},
		{script, "custom", "is a built-in profile"},
		{script, "two words", "invalid profile_name"},
		{script, "", "profile_name is required"},
		{"bench", "", ""},
		{"bench", "brute", "requires a script path"},
		{"gauntlet", "brute", "requires a script path"},
	} {
		content := fmt.Sprintf("services:\n  worker:\n    backend: ssh\n    host: builder\n    profile: %q\n    profile_name: %q\n", tc.profile, tc.name)
		if err := os.WriteFile(config, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		jobs, err := manifest(config)
		if tc.errorText != "" {
			if err == nil || !strings.Contains(err.Error(), "worker: ") || !strings.Contains(err.Error(), tc.errorText) {
				t.Errorf("%s as %q: want %q, got %v", tc.profile, tc.name, tc.errorText, err)
			}
		} else if err != nil || (jobs[0].run.profile == "custom") != (tc.profile == script) || jobs[0].run.profileName != tc.name {
			t.Errorf("%s as %q: %+v, %v", tc.profile, tc.name, jobs, err)
		}
	}
}

func TestProfileNameShown(t *testing.T) {
	store := session.Store{Dir: t.TempDir()}
	for _, s := range []*session.Session{
		{ID: "20261223-100000", Name: "named", ScriptName: "brute", Profile: "custom"},
		{ID: "20261223-100001", Name: "plain", Profile: "custom"},
		{ID: "20261223-100002", Name: "other", Profile: "bench"},
	} {
		s.Backend, s.Transport, s.Addr = "ssh", session.TransportSSH, "127.0.0.1:1"
		if err := store.SaveNew(s); err != nil {
			t.Fatal(err)
		}
	}
	for filter, want := range map[string]string{
		"profile=brute":  "20261223-100000\n",
		"profile=custom": "20261223-100000\n20261223-100001\n",
		"profile=bench":  "20261223-100002\n",
	} {
		if out, errOut, code := runJSON(t, store, "ls", "-q", "-f", filter); code != 0 || out != want {
			t.Errorf("%s: exit %d, %q, want %q, stderr %q", filter, code, out, want, errOut)
		}
	}
	out, errOut, code := runJSON(t, store, "ls", "-f", "name=named")
	if row := strings.Fields(out[strings.LastIndex(strings.TrimSpace(out), "\n")+1:]); code != 0 || len(row) < 2 || row[1] != "brute" {
		t.Errorf("ls: exit %d, %q, stderr %q", code, out, errOut)
	}
	// An import accepts only real profile names.
	if out, errOut, code := runJSON(t, store, "session", "export", "named"); code != 0 || !strings.Contains(out, `"profile":"custom"`) {
		t.Errorf("export: exit %d, %q, stderr %q", code, out, errOut)
	}
}

func TestProfileNameNeedsCustomScript(t *testing.T) {
	store := session.Store{Dir: t.TempDir()}
	s := &session.Session{ID: "20261223-100000", ScriptName: "brute", Profile: "bench", Backend: "ssh"}
	if err := store.SaveNew(s); err == nil {
		t.Error("stored a script name for a built-in profile")
	}
}

// Sessions started before a name was required can still be read and removed.
func TestUnnamedScriptCanBeRemoved(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "sortie.yaml")
	if err := os.WriteFile(config, []byte("services:\n  worker:\n    backend: ssh\n    host: builder\n    profile: ./job.sh\n"), 0600); err != nil {
		t.Fatal(err)
	}
	store := session.Store{Dir: t.TempDir()}
	for action, want := range map[string]int{"up": 2, "config": 2, "ps": 0, "down": 0} {
		args := []string{"compose", "--file", config, action}
		if action == "down" {
			args = []string{"compose", "--file", config, "--yes", action}
		}
		if out, errOut, code := runJSON(t, store, args...); code != want || want != 0 && !strings.Contains(errOut+out, "profile_name is required") {
			t.Errorf("%s: exit %d, %q, %q", action, code, out, errOut)
		}
	}
}

func TestComposeInitNamesTheScript(t *testing.T) {
	store := session.Store{Dir: t.TempDir()}
	for profile, want := range map[string]string{"./tools/brute.sh": "brute", "./bench.sh": "worker", "./my job.sh": "worker", "bench": ""} {
		config := filepath.Join(t.TempDir(), "sortie.yaml")
		if out, errOut, code := runJSON(t, store, "compose", "init", "--non-interactive", "--file", config, "--profile", profile, "--backend", "ssh", "--host", "builder"); code != 0 {
			t.Fatalf("%s: exit %d, %q, %q", profile, code, out, errOut)
		}
		cfg, err := readCompose(config)
		if err != nil || cfg.Services["worker"].ProfileName != want {
			t.Errorf("%s: named %q, %v, want %q", profile, cfg.Services["worker"].ProfileName, err, want)
		}
	}
}
