package gitrepo

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A cloned repo's .git/config is attacker-controlled when the operator
// inspects an untrusted checkout: core.fsmonitor names a command git runs on
// plain `git status`. GitCtx must pin that key (and peers) via -c so reading
// the repo never executes it.
func TestGitCtxIgnoresRepoLocalFsmonitor(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	sentinel := filepath.Join(dir, "pwned")
	script := filepath.Join(dir, "evil.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch "+sentinel+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "config", "user.email", "t@e.c")
	gitIn(t, dir, "config", "user.name", "t")
	if err := os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "init")
	// Plant the payload only after the repo exists: setup above must not run it.
	c := exec.Command("git", "-C", dir, "config", "core.fsmonitor", script)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("plant core.fsmonitor: %v\n%s", err, out)
	}
	if _, err := GitCtx(context.Background(), "-C", dir, "status", "--porcelain"); err != nil {
		t.Fatalf("GitCtx status: %v", err)
	}
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("repo-local core.fsmonitor executed during GitCtx status")
	}
}
