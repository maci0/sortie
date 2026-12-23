package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/github"
	"github.com/maci0/sortie/internal/session"
)

func TestSystemInventoryOrphansAndPrune(t *testing.T) {
	state, cache := t.TempDir(), t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	const tracked, missing = "20261212-010000", "20261212-020000"
	release := "releases/" + github.Self.Repo + "/v1.2.3/" + github.Self.Binary("v1.2.3")
	binary := filepath.Join(cache, "sortie", filepath.FromSlash(release))
	preserved := []string{
		filepath.Join(state, tracked+".json"), filepath.Join(state, "logs", tracked+".log"),
		filepath.Join(state, "logs", missing+".dropped"), filepath.Join(state, "logs", missing+".private.log"),
		filepath.Join(state, "supervisor", missing), filepath.Join(state, "events", "history.json"),
		filepath.Join(state, "nomad", "data", "raft.db"), filepath.Join(cache, "sortie", "agy", missing+".log"),
		filepath.Join(filepath.Dir(binary), ".download-1"),
	}
	for _, file := range append(slices.Clone(preserved), binary) {
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	app := &App{Out: &out, json: true, Store: session.Store{Dir: state}}
	run := func(args ...string) systemResult {
		t.Helper()
		out.Reset()
		if err := app.dispatch(context.Background(), append([]string{"system"}, args...)); err != nil {
			t.Fatal(err)
		}
		var result systemResult
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	usage := run("df").Usage
	for _, want := range []systemUsage{{"sessions", 1, 4, 0}, {"logs", 3, 12, 0}, {"nomad", 1, 4, 0}, {"release_cache", 1, 4, 4}} {
		if !slices.Contains(usage, want) {
			t.Errorf("missing usage %+v in %+v", want, usage)
		}
	}
	if got := run("orphans").Orphans; !slices.Equal(got, []string{"logs/" + missing + ".dropped", "supervisor/" + missing, "agy_cache/" + missing + ".log"}) {
		t.Errorf("orphans = %v", got)
	}
	preview := run("prune")
	if !preview.DryRun || !slices.Equal(preview.Entries, []string{release}) || len(preview.Removed) != 0 {
		t.Fatalf("preview = %+v", preview)
	}
	if _, err := os.Stat(binary); err != nil {
		t.Fatal(err)
	}
	confirmed := run("prune", "--yes")
	if confirmed.DryRun || !slices.Equal(confirmed.Removed, []string{release}) {
		t.Fatalf("confirmed = %+v", confirmed)
	}
	if _, err := os.Stat(binary); !os.IsNotExist(err) {
		t.Fatalf("release file still exists: %v", err)
	}
	for _, file := range preserved {
		if _, err := os.Stat(file); err != nil {
			t.Error(err)
		}
	}
	if err := app.dispatch(context.Background(), []string{"system", "df", "--yes"}); err == nil {
		t.Fatal("df accepted --yes")
	}
}

func TestSystemPruneRefusesLinkedRepoBeforeRemovingAnything(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	releases := filepath.Join(cache, "sortie", "releases")
	asset := filepath.Join(releases, github.Gauntlet.Repo, "v1", github.Gauntlet.Binary("v1"))
	if err := os.MkdirAll(filepath.Dir(asset), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(asset, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(releases, github.Microagent.Repo)); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	app := &App{Out: &bytes.Buffer{}}
	if err := app.dispatch(context.Background(), []string{"system", "prune", "--yes"}); err == nil {
		t.Fatal("confirmed prune accepted a linked repository")
	}
	if _, err := os.Stat(asset); err != nil {
		t.Fatalf("valid release removed before refusing linked repository: %v", err)
	}
}

func TestSystemPruneBoot(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	names, repo := []string{"sortie-tailcat-0123abcd"}, ""
	var fail error
	applied := false
	defer func(f func(context.Context, string, bool) ([]string, error)) { pruneBootTerminals = f }(pruneBootTerminals)
	pruneBootTerminals = func(_ context.Context, r string, apply bool) ([]string, error) {
		repo, applied = r, apply
		return names, fail
	}
	var out, stderr bytes.Buffer
	app := &App{Out: &out, Err: &stderr, Store: session.Store{Dir: t.TempDir()}}
	run := func(args ...string) error {
		out.Reset()
		stderr.Reset()
		return app.dispatch(t.Context(), append([]string{"system", "prune-boot"}, args...))
	}
	if err := exec.Command("git", "init", "-q", dir).Run(); err != nil {
		t.Fatal(err)
	}
	if err := run("--yes"); err == nil || repo != "" {
		t.Errorf("without a GitHub origin: %v, asked about %q", err, repo)
	}
	if err := exec.Command("git", "-C", dir, "remote", "add", "origin", "https://github.com/o/r").Run(); err != nil {
		t.Fatal(err)
	}
	// run accepts a remote alias, so this does too.
	if err := exec.Command("git", "-C", dir, "config", "url.https://github.com/.insteadOf", "gh:").Run(); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("git", "-C", dir, "remote", "set-url", "origin", "gh:o/r").Run(); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil || applied || repo != "o/r" || !strings.Contains(out.String(), "system prune-boot --yes") || !strings.Contains(out.String(), names[0]) {
		t.Errorf("preview: %v, applied %v, repo %q, %s", err, applied, repo, &out)
	}
	if err := run("--yes"); err != nil || !applied || out.String() != names[0]+"\n" {
		t.Errorf("removal: %v, applied %v, %q", err, applied, &out)
	}
	fail = errors.New("write refused")
	if err := run("--yes"); !errors.Is(err, fail) || out.Len() != 0 {
		t.Errorf("a failed removal: %v, %q", err, &out)
	}
	if err := run("x"); err == nil || !strings.Contains(err.Error(), "system prune-boot takes no arguments") {
		t.Errorf("operand: %v", err)
	}
	names, fail = nil, nil
	if err := run("--yes"); err != nil || out.Len() != 0 || !strings.Contains(stderr.String(), "no boot rendezvous") {
		t.Errorf("nothing to remove: %v, %q, %q", err, &out, &stderr)
	}
}
