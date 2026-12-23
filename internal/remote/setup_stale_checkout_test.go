package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Grok checks the repository out before setup.sh runs, from an environment Build that can be older
// than the branch, so setup.sh must bring that checkout to the pushed commit.
func TestSetupAdvancesExistingCheckout(t *testing.T) {
	machineOnly(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git needed for the checkout")
	}
	home, src := sourceRepo(t)
	work := filepath.Join(home, ".sortie", "ids", "r")
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command(realGit, append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("clone", "-q", src, work)
	git("-C", src, "commit", "-q", "--allow-empty", "-m", "pushed after the Build")
	// A tag named like the branch must not stand in for it.
	git("-C", src, "tag", "main", "HEAD~")
	bin := bashStubDir(t, map[string]string{
		"git": "if [ \"$1 $2\" = 'remote get-url' ]; then echo https://github.com/o/r.git; exit 0; fi\n" +
			"exec " + realGit + " \"$@\"\n",
		"tmux": "if [ \"$1\" = has-session ]; then exit 1; fi\nexit 0\n",
	})
	_, setup := setupSession(t, home, bin, "ids", Vars{Repo: "o/r", Branch: "main", Workdir: "~/.sortie/ids/r",
		GitName: "t", GitEmail: "t@example.com"})
	if err := setup(); err != nil {
		t.Fatalf("setup.sh: %v", err)
	}
	if got, want := git("-C", work, "rev-parse", "HEAD"), git("-C", src, "rev-parse", "refs/heads/main"); got != want {
		t.Errorf("checkout at %s, want the pushed commit %s", got, want)
	}
	if _, err := os.Stat(filepath.Join(work, "pkg", "file")); err != nil {
		t.Errorf("checkout lost its files: %v", err)
	}
}
