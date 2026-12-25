package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

func TestDiagnose(t *testing.T) {
	var out bytes.Buffer
	a := &App{Out: &out, Err: io.Discard, Version: "v1.2.3", Store: session.Store{Dir: t.TempDir()}}
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	t.Setenv("TMP", temp)
	t.Setenv("TEMP", temp)
	s := &session.Session{
		ID: "0101-010100", Name: "private-worker", Backend: "provider", Provider: "private-plugin",
		Agent: "private-handle", Transport: "ssh", Addr: "private.example:22", User: "private-user",
		Repo: "private-owner/private-repo", Branch: "private-branch", Dir: temp,
		Workdir: "~/.sortie/0101-010100/private-repo", Args: []string{"--token=secret"},
		Labels: []string{"private=secret"}, Image: "private.example/image", Keep: true,
	}
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	if err := a.dispatch(t.Context(), []string{"-o", "json", "diagnose", s.Name}); err != nil {
		t.Fatal(err)
	}
	var result map[string]string
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(slices.Sorted(maps.Keys(result)), fieldNames(schemaFor(t, "diagnose").OutputFields)) {
		t.Fatalf("unexpected output fields: %s", &out)
	}
	path := result["path"]
	if !filepath.IsAbs(path) || filepath.Dir(path) != filepath.Clean(os.TempDir()) {
		t.Fatalf("unexpected bundle path %q", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		t.Fatalf("bundle mode = %s", info.Mode())
	}
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]any
	if err := json.Unmarshal(payload, &data); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"bundle_version": float64(1), "sortie_version": "1.2.3", "os": runtime.GOOS, "arch": runtime.GOARCH,
		"backend": "provider", "profile": "gauntlet", "transport": "ssh", "rendezvous": "",
		"address_recorded": true, "agent_recorded": true, "keep": true,
	}
	if !maps.Equal(data, want) {
		t.Fatalf("unexpected bundle: %s", payload)
	}

	out.Reset()
	a.Version = "private-build+secret"
	if err := a.dispatch(t.Context(), []string{"-o", "text", "diagnose", s.ID}); err != nil {
		t.Fatal(err)
	}
	second := strings.TrimSpace(out.String())
	if second == path {
		t.Fatal("reused existing bundle path")
	}
	payload, err = os.ReadFile(second)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(payload, &data); err != nil || data["sortie_version"] != "unknown" {
		t.Fatalf("unexpected bundle for a custom build: %s (%v)", payload, err)
	}

	for _, args := range [][]string{
		{"diagnose"}, {"diagnose", s.ID, "extra"}, {"diagnose", "0101-010101"},
	} {
		out.Reset()
		if err := a.dispatch(t.Context(), args); err == nil || out.Len() != 0 {
			t.Errorf("%v: got output %q, error %v", args, &out, err)
		}
	}
	a.Out = diagnoseBrokenOutput{}
	if err := a.dispatch(t.Context(), []string{"-o", "text", "diagnose", s.ID}); err == nil {
		t.Error("diagnose succeeded with failed stdout")
	}
	paths, err := filepath.Glob(filepath.Join(os.TempDir(), "sortie-diagnose-*.json"))
	if err != nil || len(paths) != 2 {
		t.Fatalf("expected only the two reported bundles, got %v (%v)", paths, err)
	}
}

// A bundle is shared, so it holds the launch profile and not the operator's name for a script.
func TestDiagnoseOmitsScriptName(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	t.Setenv("TMP", temp)
	t.Setenv("TEMP", temp)
	var out bytes.Buffer
	a := &App{Out: &out, Err: io.Discard, Store: session.Store{Dir: t.TempDir()}}
	s := &session.Session{ID: "0101-010100", Backend: "ssh", Transport: "ssh", Addr: "private.example:22", Profile: "custom", ScriptName: "private-project"}
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	if err := a.dispatch(t.Context(), []string{"diagnose", s.ID}); err != nil {
		t.Fatal(err)
	}
	payload, err := os.ReadFile(strings.TrimSpace(out.String()))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(payload), `"profile": "custom"`) || strings.Contains(string(payload), "private") {
		t.Errorf("unexpected bundle: %s", payload)
	}
}

// Session records store ntfy as "", like a backend that uses no rendezvous. The bundle tells them apart.
func TestDiagnoseNamesRendezvous(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	t.Setenv("TMP", temp)
	t.Setenv("TEMP", temp)
	for _, tt := range []struct{ backend, flag, want string }{
		{"grok", "", "boot"},
		{"grok", "tailcat", "tailcat"},
		{"agy", "", "tailcat"},
		{"grok", "ntfy", "ntfy"},
		{"agy", "ntfy", "ntfy"},
		{"ssh", "", ""},
		{"provider", "", ""},
	} {
		var out bytes.Buffer
		a := &App{Out: &out, Err: io.Discard, Store: session.Store{Dir: t.TempDir()}}
		s := &session.Session{ID: "0101-010100", Backend: tt.backend, Profile: "shell", Rendezvous: recordedRendezvous(tt.flag, tt.backend, tt.backend == "grok" || tt.backend == "agy")}
		switch tt.backend {
		case "ssh":
			s.Transport, s.Addr = "ssh", "private.example:22"
		case "provider":
			s.Provider = "lab"
		}
		if err := a.Store.SaveNew(s); err != nil {
			t.Fatal(err)
		}
		if err := a.dispatch(t.Context(), []string{"diagnose", s.ID}); err != nil {
			t.Fatal(err)
		}
		payload, err := os.ReadFile(strings.TrimSpace(out.String()))
		if err != nil {
			t.Fatal(err)
		}
		var bundle diagnosticBundle
		if err := json.Unmarshal(payload, &bundle); err != nil {
			t.Fatal(err)
		}
		if bundle.Rendezvous != tt.want {
			t.Errorf("%s with --rendezvous=%q: bundle says %q, want %q", tt.backend, tt.flag, bundle.Rendezvous, tt.want)
		}
	}
}

type diagnoseBrokenOutput struct{}

func (diagnoseBrokenOutput) Write([]byte) (int, error) {
	return 0, io.ErrClosedPipe
}
