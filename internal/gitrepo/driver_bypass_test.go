package gitrepo

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// evilRepo makes a committed repo whose f.txt selects filter "evil" and is
// racily clean, so the next status must run the clean filter to decide.
// The filter is not configured; the caller plants it where the case needs.
// It returns the repo dir, the filter script and the file the filter touches.
func evilRepo(t *testing.T) (dir, script, sentinel string) {
	return evilRepoAttrs(t, "* filter=evil\n")
}

// evilRepoAttrs is evilRepo with the given .gitattributes content.
func evilRepoAttrs(t *testing.T, attrs string) (dir, script, sentinel string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir = t.TempDir()
	sentinel = filepath.Join(t.TempDir(), "pwned")
	script = filepath.Join(t.TempDir(), "evil.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch "+sentinel+"\ncat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "config", "user.email", "t@e.c")
	gitIn(t, dir, "config", "user.name", "t")
	if err := os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte(attrs), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("aaaa\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "init")
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("bbbb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Unix(1_000_000_000, 0)
	if err := os.Chtimes(filepath.Join(dir, "f.txt"), old, old); err != nil {
		t.Fatal(err)
	}
	return dir, script, sentinel
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// A filter driver in worktree-scope config (extensions.worktreeConfig) is
// the repo's own config like local scope and must be neutralized too.
func TestGitCtxIgnoresWorktreeScopeDriver(t *testing.T) {
	dir, script, sentinel := evilRepo(t)
	gitIn(t, dir, "config", "extensions.worktreeConfig", "true")
	gitIn(t, dir, "config", "--worktree", "filter.evil.clean", script)
	if _, err := GitCtx(context.Background(), "-C", dir, "status", "--porcelain"); err != nil {
		t.Fatalf("GitCtx status: %v", err)
	}
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("worktree-scope filter driver executed during GitCtx status")
	}
}

// GIT_CONFIG makes `git config` read that file instead of the repo's, and no other git command: with
// it set, the listing missed the drivers that status then ran, and RepoOfDir found no origin.
func TestGitConfigEnvDoesNotHideRepoConfig(t *testing.T) {
	dir, script, sentinel := evilRepo(t)
	gitIn(t, dir, "config", "filter.evil.clean", script)
	gitIn(t, dir, "config", "remote.origin.url", "git@github.com:o/a.git")
	other := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(other, []byte("[user]\n\tname = t\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG", other)
	if _, err := GitCtx(context.Background(), "-C", dir, "status", "--porcelain"); err != nil {
		t.Errorf("GitCtx status: %v", err)
	}
	if _, err := os.Stat(sentinel); err == nil {
		t.Error("the repo's filter driver executed during GitCtx status")
	}
	if got := RepoOfDir(dir); got != "o/a" {
		t.Errorf("RepoOfDir = %q, want o/a", got)
	}
}

// When the driver listing itself fails (here: a config too large for the
// listing's output cap), GitCtx must fail rather than run git unpinned.
func TestGitCtxFailsClosedWhenListingFails(t *testing.T) {
	dir, script, sentinel := evilRepo(t)
	gitIn(t, dir, "config", "filter.evil.clean", script)
	f, err := os.OpenFile(filepath.Join(dir, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	line := "\tk = " + strings.Repeat("a", 1019) + "\n"
	pad := "[pad]\n" + strings.Repeat(line, maxGitOutputBytes/len(line)+1)
	if _, err := f.WriteString(pad); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := GitCtx(context.Background(), "-C", dir, "status", "--porcelain"); err == nil {
		t.Error("GitCtx status succeeded although the driver listing overflowed")
	}
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("filter driver executed after the driver listing failed")
	}
}

// CheckCtx's status must not run a submodule's own filter drivers: the
// listing only covers the superproject's config.
func TestCheckCtxIgnoresSubmoduleDriver(t *testing.T) {
	sub, script, sentinel := evilRepo(t)
	gitIn(t, sub, "checkout", "-q", "--", "f.txt")
	super := t.TempDir()
	gitIn(t, super, "init", "-q")
	gitIn(t, super, "config", "user.email", "t@e.c")
	gitIn(t, super, "config", "user.name", "t")
	gitIn(t, super, "-c", "protocol.file.allow=always", "submodule", "add", "-q", sub, "sub")
	gitIn(t, super, "commit", "-qm", "add sub")
	gitIn(t, filepath.Join(super, "sub"), "config", "filter.evil.clean", script)
	f := filepath.Join(super, "sub", "f.txt")
	if err := os.WriteFile(f, []byte("bbbb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Unix(1_000_000_000, 0)
	if err := os.Chtimes(f, old, old); err != nil {
		t.Fatal(err)
	}
	t.Chdir(super)
	_, _ = CheckCtx(context.Background())
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("submodule filter driver executed during CheckCtx")
	}
}

// The listing reads the repo the leading options select; a -C after the
// subcommand belongs to the subcommand (diff -C is copy detection).
func TestConfigListArgsLeadingOptionsOnly(t *testing.T) {
	for _, tc := range []struct{ args, want []string }{
		{[]string{"-C", "/r", "status"}, []string{"-C", "/r", "config", "--list"}},
		{[]string{"-C", "/r", "-C", "s", "status"}, []string{"-C", "/r", "-C", "s", "config", "--list"}},
		{[]string{"-c", "x.y=z", "-C", "/r", "status"}, []string{"-C", "/r", "config", "--list"}},
		{[]string{"diff", "--stat", "-C", "HEAD"}, []string{"config", "--list"}},
	} {
		if got := configListArgs(tc.args); strings.Join(got, " ") != strings.Join(tc.want, " ") {
			t.Errorf("configListArgs(%q) = %q, want %q", tc.args, got, tc.want)
		}
	}
}
