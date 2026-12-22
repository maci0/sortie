package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A racer that wins mkdir can be
// paused before it moves .git; the other racer's ~1s poll then times out,
// clears the claim and publishes first. The first racer then publishes into
// the second's checkout, so its moves must not nest a tree there (.git/.git,
// pkg/pkg). The mv stub delays only .git, forcing that interleaving.
func TestSetupCloneStaleBreakDoesNotNest(t *testing.T) {
	machineOnly(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git needed for the clone race")
	}
	realMv := "/bin/mv"
	if _, err := os.Stat(realMv); err != nil {
		realMv = "/usr/bin/mv"
	}
	if _, err := os.Stat(realMv); err != nil {
		t.Skip("mv needed for the clone race")
	}
	home, src := sourceRepo(t)
	// .git lands after the loser's ten 0.1s polls (~1s) have expired.
	bin := bashStubDir(t, map[string]string{
		"git": "if [ \"$1\" = clone ]; then exec " + realGit + " clone -q --branch main " + src + " \"${@: -1}\"; fi\n" +
			"if [ \"$1\" = remote ]; then echo \"https://github.com/o/r.git\"; exit 0; fi\nexit 0\n",
		"mv": "for a in \"$@\"; do case \"$a\" in */.git) sleep 2 ;; esac; done\n" +
			"exec " + realMv + " \"$@\"\n",
		"tmux": "if [ \"$1\" = has-session ]; then exit 1; fi\nexit 0\n",
		"curl": "exit 0\n", "sha256sum": "exit 0\n",
	})
	d, setup := setupSession(t, home, bin, "idn", Vars{Repo: "o/r", Branch: "main",
		Workdir: "~/.sortie/idn/r"})
	work := filepath.Join(d, "r")
	for _, err := range racing(setup) {
		if err != nil {
			t.Fatalf("racing setup.sh: %v (both must converge on one checkout)", err)
		}
	}
	for _, nested := range []string{".git/.git", "pkg/pkg"} {
		if _, err := os.Stat(filepath.Join(work, nested)); err == nil {
			t.Errorf("racer nested its tree at %s", nested)
		}
	}
	if _, err := os.Stat(filepath.Join(work, "pkg", "file")); err != nil {
		t.Fatalf("checkout missing pkg/file after race: %v", err)
	}
	noCloneTemp(t, d)
}
