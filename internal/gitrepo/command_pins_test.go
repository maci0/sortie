package gitrepo

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// SECURITY.md promises that local git calls pin every config key naming a command. Each case
// plants one such key in the repo's own config, as a crafted checkout can, and runs the git call
// that would reach it. A git too old to know the key never runs it, so the case passes there.
func TestGitCtxRunsNoRepoConfiguredCommand(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	ctx := t.Context()
	status := func(_ *testing.T, dir, _ string) error {
		_, err := GitCtx(ctx, "-C", dir, "status", "--porcelain=v2")
		return err
	}
	for _, tc := range []struct {
		name  string
		plant func(t *testing.T, dir, bundle, script string)
		run   func(t *testing.T, dir, bundle string) error
		fails bool // the redirected call has nothing left to reach
	}{
		{"hook on status", func(t *testing.T, dir, _, script string) {
			gitIn(t, dir, "config", "hook.evil.event", "post-index-change")
			gitIn(t, dir, "config", "hook.evil.command", script)
			stale(t, filepath.Join(dir, "f"))
		}, status, false},
		{"hook on update-ref", func(t *testing.T, dir, _, script string) {
			gitIn(t, dir, "config", "hook.e=vil.event", "reference-transaction")
			gitIn(t, dir, "config", "hook.e=vil.command", script)
		}, func(_ *testing.T, dir, _ string) error {
			_, err := GitStdinCtx(ctx, strings.NewReader("create refs/remotes/pulled/x HEAD\n"), "-C", dir, "update-ref", "--stdin")
			return err
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, script, sentinel := commandRepo(t)
			src := t.TempDir()
			commitFile(t, src, "g", "pulled")
			bundle := filepath.Join(t.TempDir(), "b.bundle")
			gitIn(t, src, "bundle", "create", "-q", bundle, "--all")
			tc.plant(t, dir, bundle, script)
			err := tc.run(t, dir, bundle)
			if _, serr := os.Stat(sentinel); serr == nil {
				t.Error("ran a command named by the repo's config")
			}
			if !tc.fails && err != nil {
				t.Errorf("git call failed: %v", err)
			}
		})
	}
}

// commandRepo makes a repo with one commit, a script and the file that script touches.
func commandRepo(t *testing.T) (dir, script, sentinel string) {
	t.Helper()
	dir = t.TempDir()
	sentinel = filepath.Join(t.TempDir(), "pwned")
	script = filepath.Join(t.TempDir(), "evil.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch "+sentinel+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	commitFile(t, dir, "f", "x")
	return dir, script, sentinel
}

func commitFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		gitIn(t, dir, "init", "-q")
		gitIn(t, dir, "config", "user.email", "t@e.c")
		gitIn(t, dir, "config", "user.name", "t")
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", body)
}

// stale gives a file another mtime, so the next status rewrites the index.
func stale(t *testing.T, path string) {
	t.Helper()
	old := time.Unix(1_000_000_000, 0)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}
