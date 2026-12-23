package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
)

// submoduleFixture gives the machine's pushed checkout the submodule lib, pinned to a commit on no branch
// of its origin, with nothing left to save.
func submoduleFixture(t *testing.T) (f *fixture, repo, lib string) {
	t.Helper()
	f = newFixture(t)
	repo, lib = filepath.Join(f.remoteD, "repo"), filepath.Join(f.remoteD, "repo", "lib")
	src := filepath.Join(t.TempDir(), "lib-src")
	git(t, f.remoteD, "init", "-q", "-b", "main", src)
	git(t, src, "commit", "-q", "--allow-empty", "-m", "lib base")
	git(t, repo, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", src, "lib")
	git(t, lib, "checkout", "-q", "--detach")
	git(t, repo, "commit", "-q", "-m", "add lib")
	git(t, repo, "push", "-q", "origin", "HEAD:main")
	git(t, repo, "fetch", "-q", "origin")
	git(t, f.local, "fetch", "-q", "origin")
	return f, repo, lib
}

// pull fetches no submodule, so work inside one is on the machine only, whatever the checkout around it says.
func TestRemoveRefusesSubmoduleWork(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, repo, lib string){
		"uncommitted": func(t *testing.T, _, lib string) {
			if err := os.WriteFile(filepath.Join(lib, "fix.c"), []byte("fix"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"committed and its pin pushed": func(t *testing.T, repo, lib string) {
			git(t, lib, "commit", "-q", "--allow-empty", "-m", "fix lib")
			git(t, repo, "commit", "-q", "-am", "bump lib")
			git(t, repo, "push", "-q", "origin", "HEAD:main")
		},
		"committed and pulled": func(t *testing.T, _, lib string) {
			git(t, lib, "commit", "-q", "--allow-empty", "-m", "fix lib")
		},
		"committed and only tagged": func(t *testing.T, _, lib string) {
			git(t, lib, "commit", "-q", "--allow-empty", "-m", "fix lib")
			git(t, lib, "tag", "backup")
			git(t, lib, "reset", "-q", "--hard", "HEAD^")
		},
		"committed in a shallow clone": func(t *testing.T, repo, lib string) {
			src := git(t, lib, "remote", "get-url", "origin")
			git(t, src, "tag", "v1")
			git(t, repo, "clone", "-q", "--depth=1", "--branch=v1", "file://"+src, "deps/x")
			git(t, filepath.Join(repo, "deps", "x"), "commit", "-q", "--allow-empty", "-m", "fix x")
		},
		"below a submodule added since the launch": func(t *testing.T, repo, lib string) {
			src := filepath.Join(t.TempDir(), "deep-src")
			git(t, repo, "init", "-q", src)
			git(t, src, "commit", "-q", "--allow-empty", "-m", "deep base")
			git(t, lib, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", src, "deep")
			git(t, filepath.Join(lib, "deep"), "commit", "-q", "--allow-empty", "-m", "fix deep")
			git(t, lib, "commit", "-q", "-am", "add deep")
			git(t, lib, "update-ref", "refs/remotes/origin/pushed", "HEAD")
			git(t, repo, "commit", "-q", "-am", "bump lib")
			git(t, repo, "push", "-q", "origin", "HEAD:main")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, repo, lib := submoduleFixture(t)
			change(t, repo, lib)
			if err := f.run("pull", f.s.ID); err != nil {
				t.Fatalf("pull: %v\n%s", err, f.err)
			}
			err := f.run("rm", f.s.ID)
			if _, serr := os.Stat(lib); serr != nil || err == nil || !strings.Contains(err.Error(), "submodule") {
				t.Fatalf("rm = %v, submodule on the machine: %v; want a refusal that names the submodule", err, serr)
			}
		})
	}
	t.Run("clean", func(t *testing.T) {
		f, _, _ := submoduleFixture(t)
		if err := f.run("rm", f.s.ID); err != nil {
			t.Fatalf("rm = %v", err)
		}
	})
}

// Git fetches a commit without its parents only from another repository, so nobody made it on the machine,
// though no remote branch there has it.
func TestRemoveAcceptsShallowClones(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, repo, lib, src string){
		"submodule at a pin pushed since the launch": func(t *testing.T, repo, lib, src string) {
			git(t, src, "commit", "-q", "--allow-empty", "-m", "pinned")
			pin := git(t, src, "rev-parse", "HEAD")
			git(t, src, "commit", "-q", "--allow-empty", "-m", "tip")
			git(t, repo, "update-index", "--cacheinfo", "160000,"+pin+",lib")
			git(t, repo, "commit", "-q", "-m", "bump lib")
			git(t, repo, "push", "-q", "origin", "HEAD:main")
			for _, dir := range []string{lib, filepath.Join(repo, ".git", "modules", "lib")} {
				if err := os.RemoveAll(dir); err != nil {
					t.Fatal(err)
				}
			}
			git(t, repo, "config", "submodule.lib.url", "file://"+src)
			git(t, repo, "-c", "protocol.file.allow=always", "submodule", "--quiet", "update", "--depth=1")
		},
		"dependency cloned at a tag": func(t *testing.T, repo, _, src string) {
			git(t, src, "tag", "v1")
			git(t, repo, "clone", "-q", "--depth=1", "--branch=v1", "file://"+src, "deps/x")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, repo, lib := submoduleFixture(t)
			src := git(t, lib, "remote", "get-url", "origin")
			git(t, src, "config", "uploadpack.allowAnySHA1InWant", "true")
			change(t, repo, lib, src)
			if err := f.run("pull", f.s.ID); err != nil {
				t.Fatalf("pull: %v\n%s", err, f.err)
			}
			if err := f.run("rm", f.s.ID); err != nil {
				t.Fatalf("rm = %v", err)
			}
		})
	}
}

// The list goes through the login shell, and through submodules of submodules and linked worktrees.
func TestNestedCmdInLoginShells(t *testing.T) {
	home, src := t.TempDir(), t.TempDir()
	repo, deep, lib := filepath.Join(home, "repo"), filepath.Join(src, "deep"), filepath.Join(src, "lib")
	if err := os.MkdirAll(filepath.Join(home, ".sortie", "0101-000000"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{deep, lib, repo} {
		git(t, src, "init", "-q", dir)
		git(t, dir, "commit", "-q", "--allow-empty", "-m", "base")
	}
	add := func(dir, from, name string) {
		t.Helper()
		git(t, dir, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", from, name)
		git(t, dir, "commit", "-q", "-m", "add "+name)
	}
	add(lib, deep, "deep")
	add(repo, lib, "it's %s lib")
	add(repo, deep, "clean")
	sub := filepath.Join(repo, "it's %s lib")
	git(t, sub, "-c", "protocol.file.allow=always", "submodule", "--quiet", "update", "--init")
	base := git(t, repo, "rev-parse", "HEAD")
	write := func(path string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("work"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(sub, "stashed"))
	git(t, sub, "stash", "push", "-q", "--include-untracked", "-m", "kept for later")
	write(filepath.Join(sub, "deep", "draft"))
	cmd := worktreeCmd(&session.Session{ID: "0101-000000", Workdir: "~/repo"}) + " && " + nestedCmd + ` && nested . "$t" ` + remote.Quote(base) + ` "" && echo end`
	for _, shell := range []string{"bash", "zsh", "dash"} {
		t.Run(shell, func(t *testing.T) {
			if _, err := exec.LookPath(shell); err != nil {
				t.Skipf("%s not installed", shell)
			}
			run := func() (string, error) {
				c := exec.Command(shell, "-c", cmd)
				c.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
				out, err := c.Output()
				return string(out), err
			}
			out, err := run()
			if err != nil || !strings.HasPrefix(out, "submodule it's %s lib: ") || !strings.Contains(out, "kept for later\n") ||
				!strings.Contains(out, "\nsubmodule it's %s lib/deep: ") || strings.Count(out, "uncommitted changes") != 1 ||
				strings.Contains(out, "base") || strings.Contains(out, "clean") || !strings.HasSuffix(out, "\nend\n") {
				t.Errorf("nested = %v\n%s", err, out)
			}
			// A repository that cannot be checked fails the whole check.
			head := filepath.Join(repo, ".git", "modules", "clean", "index")
			b, err := os.ReadFile(head)
			if err != nil {
				t.Fatal(err)
			}
			write(head)
			if out, err := run(); err == nil || strings.Contains(out, "end") {
				t.Errorf("nested beside a broken submodule = %v\n%s", err, out)
			}
			if err := os.WriteFile(head, b, 0o600); err != nil {
				t.Fatal(err)
			}
		})
	}
}
