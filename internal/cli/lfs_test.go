package cli

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// putLFS leaves in repo what Git LFS does for an added file: a pointer in the checkout and the content in
// its store.
func putLFS(t *testing.T, repo, name, content string) {
	t.Helper()
	oid := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	store := filepath.Join(git(t, repo, "rev-parse", "--path-format=absolute", "--git-common-dir"), "lfs", "objects", oid[:2], oid[2:4])
	if err := os.MkdirAll(store, 0o700); err != nil {
		t.Fatal(err)
	}
	pointer := fmt.Sprintf("version https://git-lfs.github.com/spec/v1\noid sha256:%s\nsize %d\n", oid, len(content))
	for path, body := range map[string]string{filepath.Join(store, oid): content, filepath.Join(repo, name): pointer} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// pull brings the pointer of a Git LFS file, so until a push the content is on the machine only.
func TestRemoveRefusesUnpushedLFSContent(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, repo string){
		"committed": func(t *testing.T, repo string) {
			putLFS(t, repo, "model.bin", "weights")
			git(t, repo, "add", "-A")
			git(t, repo, "commit", "-q", "-m", "add the model")
		},
		"uncommitted": func(t *testing.T, repo string) { putLFS(t, repo, "model.bin", "weights") },
		"stashed": func(t *testing.T, repo string) {
			putLFS(t, repo, "model.bin", "weights")
			git(t, repo, "stash", "push", "-q", "--include-untracked")
		},
		"in a linked worktree": func(t *testing.T, repo string) {
			linked := filepath.Join(t.TempDir(), "linked")
			git(t, repo, "worktree", "add", "-q", "--detach", linked)
			putLFS(t, linked, "model.bin", "weights")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			repo := filepath.Join(f.remoteD, "repo")
			change(t, repo)
			if err := f.run("pull", f.s.ID); err != nil {
				t.Fatalf("pull: %v\n%s", err, f.err)
			}
			err := f.run("rm", f.s.ID)
			if _, serr := os.Stat(repo); serr != nil || err == nil || !strings.Contains(err.Error(), "Git LFS") {
				t.Fatalf("rm = %v, checkout: %v; want a refusal that names Git LFS", err, serr)
			}
			if err := f.run("rm", "--force", f.s.ID); err != nil {
				t.Fatal(err)
			}
			if got, want := f.droppedEvidence(t), fmt.Sprintf("%x", sha256.Sum256([]byte("weights"))); !strings.Contains(got, want) {
				t.Errorf("evidence = %q, want %s", got, want)
			}
		})
	}
	// Files a clone or fetch downloaded are on the server, also when the checkout is behind it.
	t.Run("pushed", func(t *testing.T) {
		f := newFixture(t)
		repo := filepath.Join(f.remoteD, "repo")
		for _, content := range []string{"first", "second"} {
			putLFS(t, repo, "model.bin", content)
			git(t, repo, "add", "-A")
			git(t, repo, "commit", "-q", "-m", content)
		}
		git(t, repo, "push", "-q", "origin", "HEAD:main")
		git(t, repo, "fetch", "-q", "origin")
		git(t, repo, "reset", "-q", "--hard", "HEAD^")
		if err := f.run("rm", f.s.ID); err != nil {
			t.Fatalf("rm = %v", err)
		}
	})
}

// A merge of files the server has leaves only the merge itself to pull.
func TestRemoveAfterMergingPushedLFSContent(t *testing.T) {
	f := newFixture(t)
	repo := filepath.Join(f.remoteD, "repo")
	putLFS(t, repo, "model.bin", "weights")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "add the model")
	git(t, repo, "push", "-q", "origin", "HEAD:main")
	git(t, repo, "fetch", "-q", "origin")
	git(t, repo, "checkout", "-q", "-b", "topic", f.s.Base)
	git(t, repo, "commit", "-q", "--allow-empty", "-m", "topic")
	git(t, repo, "merge", "-q", "--no-edit", "origin/main")
	if err := f.run("pull", f.s.ID); err != nil {
		t.Fatalf("pull: %v\n%s", err, f.err)
	}
	if err := f.run("rm", f.s.ID); err != nil {
		t.Fatalf("rm = %v", err)
	}
}

// A commit that moves, copies or restores files the server has adds no content, so nothing is left once the
// commit is pulled.
func TestRemoveAfterMovingPushedLFSContent(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, repo string){
		"renamed": func(t *testing.T, repo string) {
			git(t, repo, "mv", "model.bin", "weights.bin")
			git(t, repo, "commit", "-q", "-m", "rename the model")
		},
		"renamed, uncommitted": func(t *testing.T, repo string) { git(t, repo, "mv", "model.bin", "weights.bin") },
		"reverted":             func(t *testing.T, repo string) { git(t, repo, "revert", "--no-edit", "HEAD") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			repo := filepath.Join(f.remoteD, "repo")
			for _, content := range []string{"first", "second"} {
				putLFS(t, repo, "model.bin", content)
				git(t, repo, "add", "-A")
				git(t, repo, "commit", "-q", "-m", content)
			}
			git(t, repo, "push", "-q", "origin", "HEAD:main")
			git(t, repo, "fetch", "-q", "origin")
			change(t, repo)
			if err := f.run("pull", f.s.ID); err != nil {
				t.Fatalf("pull: %v\n%s", err, f.err)
			}
			if err := f.run("rm", f.s.ID); err != nil {
				t.Fatalf("rm = %v", err)
			}
		})
	}
}

func TestLFSCmdInLoginShells(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(home, "repo")
	if err := os.MkdirAll(filepath.Join(home, ".sortie", "0101-000000"), 0o700); err != nil {
		t.Fatal(err)
	}
	git(t, home, "init", "-q", repo)
	git(t, repo, "commit", "-q", "--allow-empty", "-m", "base")
	base := git(t, repo, "rev-parse", "HEAD")
	cmd := worktreeCmd(&session.Session{ID: "0101-000000", Workdir: "~/repo"}) + " && " + lfsCmd + ` && lfs git diff-tree -r HEAD "$t" && echo end`
	for _, shell := range []string{"bash", "zsh", "dash"} {
		t.Run(shell, func(t *testing.T) {
			if _, err := exec.LookPath(shell); err != nil {
				t.Skipf("%s not installed", shell)
			}
			run := func(cmd string) (string, error) {
				c := exec.Command(shell, "-c", cmd)
				c.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
				out, err := c.Output()
				return string(out), err
			}
			for _, path := range []string{filepath.Join(".git", "lfs"), "new.bin"} { // left by the shell before
				if err := os.RemoveAll(filepath.Join(repo, path)); err != nil {
					t.Fatal(err)
				}
			}
			if out, err := run(cmd); err != nil || out != "end\n" {
				t.Errorf("without Git LFS = %q, %v", out, err)
			}
			putLFS(t, repo, "it's a model.bin", "weights")
			want := fmt.Sprintf("Git LFS file %x\nend\n", sha256.Sum256([]byte("weights")))
			if out, err := run(cmd); err != nil || out != want {
				t.Errorf("lfs = %q, %v, want %q", out, err, want)
			}
			if out, err := run(strings.Replace(cmd, "-r HEAD", "-r missing", 1)); err == nil || strings.Contains(out, "end") {
				t.Errorf("a failed diff = %q, %v, want an error", out, err)
			}
			git(t, repo, "add", "-A")
			git(t, repo, "commit", "-q", "-m", "add the model")
			git(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD")
			git(t, repo, "mv", "it's a model.bin", "weights.bin")
			putLFS(t, repo, "new.bin", "more weights")
			want = fmt.Sprintf("Git LFS file %x\nend\n", sha256.Sum256([]byte("more weights")))
			if out, err := run(cmd); err != nil || out != want {
				t.Errorf("lfs beside a renamed file = %q, %v, want %q", out, err, want)
			}
			git(t, repo, "update-ref", "-d", "refs/remotes/origin/main")
			git(t, repo, "reset", "-q", "--hard", base)
		})
	}
}
