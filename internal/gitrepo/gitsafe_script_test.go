package gitrepo

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// scripts/sortie-git-safe.sh applies GitCtx's driver pins to interactive git. Each case plants
// the evil filter where the case needs it and runs the wrapper; the filter must never run and
// the command must still work.
func TestGitSafeScriptPinsDrivers(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "sortie-git-safe.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not on PATH")
	}
	run := func(t *testing.T, dir string, args ...string) error {
		t.Helper()
		c := exec.Command("sh", append([]string{script}, args...)...)
		c.Dir = dir
		c.Env = append(os.Environ(), "TMPDIR="+t.TempDir())
		out, err := c.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w: %s", err, out)
		}
		return nil
	}
	for _, tc := range []struct {
		name  string
		plant func(t *testing.T, dir, script string)
		args  func(dir string) (cwd string, args []string)
	}{
		{"local", func(t *testing.T, dir, s string) { gitIn(t, dir, "config", "filter.evil.clean", s) },
			func(dir string) (string, []string) { return t.TempDir(), []string{"-C", dir, "status"} }},
		{"worktree scope", func(t *testing.T, dir, s string) {
			gitIn(t, dir, "config", "extensions.worktreeConfig", "true")
			gitIn(t, dir, "config", "--worktree", "filter.evil.clean", s)
		}, func(dir string) (string, []string) { return t.TempDir(), []string{"-C", dir, "status"} }},
		{"past 64 pins", func(t *testing.T, dir, s string) {
			for i := range 70 {
				gitIn(t, dir, "config", fmt.Sprintf("filter.pad%d.clean", i), "cat")
			}
			gitIn(t, dir, "config", "filter.evil.clean", s)
		}, func(dir string) (string, []string) { return t.TempDir(), []string{"-C", dir, "status"} }},
		{"-C after the subcommand", func(t *testing.T, dir, s string) { gitIn(t, dir, "config", "filter.evil.clean", s) },
			func(dir string) (string, []string) { return dir, []string{"diff", "--stat", "-C", "HEAD"} }},
		{"signature program", func(t *testing.T, dir, s string) {
			gitIn(t, dir, "config", "gpg.program", s)
			gitIn(t, dir, "config", "log.showSignature", "true")
			signCommit(t, dir)
		}, func(dir string) (string, []string) { return t.TempDir(), []string{"-C", dir, "log", "--format=%G?"} }},
		{"diff", func(t *testing.T, dir, s string) { gitIn(t, dir, "config", "filter.evil.clean", s) },
			func(dir string) (string, []string) { return t.TempDir(), []string{"-C", dir, "diff"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, evil, sentinel := evilRepo(t)
			tc.plant(t, dir, evil)
			cwd, args := tc.args(dir)
			if err := run(t, cwd, args...); err != nil {
				t.Errorf("sortie-git-safe %v: %v", args, err)
			}
			if _, err := os.Stat(sentinel); err == nil {
				t.Errorf("sortie-git-safe %v ran the repo's filter driver", args)
			}
		})
	}
}

// signCommit moves HEAD to a commit carrying a signature, which git verifies with gpg.program.
func signCommit(t *testing.T, dir string) {
	t.Helper()
	body := "tree " + gitRun(t, dir, "rev-parse", "HEAD^{tree}") + "\nauthor a <a@example> 0 +0000\ncommitter a <a@example> 0 +0000\n" +
		"gpgsig -----BEGIN PGP SIGNATURE-----\n \n AAAA\n -----END PGP SIGNATURE-----\n\nsigned\n"
	path := filepath.Join(t.TempDir(), "commit")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "update-ref", "HEAD", gitRun(t, dir, "hash-object", "-t", "commit", "-w", path))
}
