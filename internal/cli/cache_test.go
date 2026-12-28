package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/github"
	"github.com/maci0/sortie/internal/session"
)

func TestCachePrunePreviewAndScope(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", dir)
	const tag = "v1.2.3"
	binary := filepath.Join("releases", github.Gauntlet.Repo, tag, github.Gauntlet.Binary(tag))
	partial := filepath.Join(filepath.Dir(binary), ".download-1234")
	keep := []string{partial, "agy/20261212-123456.log", "grok.lock", "sessions/20261212-123456.json", "nomad/data/raft.db", "releases/other/app/v1.2.3/file"}
	for _, path := range append([]string{binary}, keep...) {
		path = filepath.Join(dir, "sortie", path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.ToSlash(binary)
	var out bytes.Buffer
	app := &App{Out: &out, json: true}
	run := func(args ...string) (entries, removed []string, dryRun bool) {
		t.Helper()
		out.Reset()
		if err := app.dispatch(context.Background(), append([]string{"cache"}, args...)); err != nil {
			t.Fatal(err)
		}
		var result struct {
			Entries []string
			Removed []string
			DryRun  bool `json:"dry_run"`
		}
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Entries, result.Removed, result.DryRun
	}
	for _, action := range []string{"ls", "prune"} {
		entries, removed, dryRun := run(action)
		if len(entries) != 1 || entries[0] != path || len(removed) != 0 || dryRun != (action == "prune") {
			t.Fatalf("%s: %s", action, &out)
		}
		if _, err := os.Stat(filepath.Join(dir, "sortie", binary)); err != nil {
			t.Fatal(err)
		}
	}
	if err := app.dispatch(context.Background(), []string{"cache", "ls", "--yes"}); err == nil {
		t.Fatal("ls accepted --yes")
	}
	if _, removed, dryRun := run("prune", "--yes"); len(removed) != 1 || removed[0] != path || dryRun {
		t.Fatalf("prune --yes: %s", &out)
	}
	if entries, removed, _ := run("prune", "--yes"); len(entries) != 0 || len(removed) != 0 {
		t.Fatalf("repeated prune: %s", &out)
	}
	for _, path := range keep {
		if _, err := os.Stat(filepath.Join(dir, "sortie", path)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCachePruneRefusesLinkedReleaseTree(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", dir)
	const tag = "v1.2.3"
	other := t.TempDir()
	asset := filepath.Join(other, github.Gauntlet.Repo, tag, github.Gauntlet.Binary(tag))
	if err := os.MkdirAll(filepath.Dir(asset), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(asset, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "sortie")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(root, "releases")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	app := &App{Out: &bytes.Buffer{}}
	if err := app.dispatch(context.Background(), []string{"cache", "prune", "--yes"}); err == nil {
		t.Fatal("prune accepted a linked release directory")
	}
	if _, err := os.Stat(asset); err != nil {
		t.Fatal(err)
	}
}

func TestDoctorAllReportsOptionalPrerequisitesWithoutCloud(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("PATH", dir)
	t.Setenv("SORTIE_SSH_KEY", filepath.Join(dir, "missing"))
	t.Setenv("SSH_AUTH_SOCK", "")
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("K0S_TOKEN", "")
	t.Setenv("SORTIE_NOMAD_MODE", "external")
	t.Setenv("NOMAD_SERVERS", "")
	t.Setenv("SORTIE_EXPERIMENTAL_AGY", "1")
	var out bytes.Buffer
	app := &App{Out: &out, Store: session.Store{Dir: dir}}
	_ = app.dispatch(context.Background(), []string{"doctor", "--all", "--backend=agy", "--provider=demo", "--profile=shell"})
	for _, name := range []string{"grok login ~/.grok/auth.json: no such file", "external provider on PATH: sortie-provider-demo: not found", "SSH server", "ntfy rendezvous", "boot rendezvous", "gitref rendezvous, GitHub repo", "tailnet rendezvous, this machine: tailscale is not on PATH", "k0s worker environment", "worker host prerequisites", "external Nomad worker configuration", "paseo on PATH (optional): not found"} {
		if !strings.Contains(out.String(), "warn  "+name) {
			t.Errorf("missing warning for %s in:\n%s", name, &out)
		}
	}
	for _, name := range topicNames("rendezvous") {
		if !strings.Contains(strings.ToLower(out.String()), "warn  "+name+" rendezvous") {
			t.Errorf("no row for the %s rendezvous in:\n%s", name, &out)
		}
	}
}
