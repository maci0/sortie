package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Two setup.sh runs racing before either has
// a checkout must both exit 0 leaving one whole checkout. A plain clone
// into $WORKDIR fails the loser with "destination already exists" and
// launch rollback wipes the winner's checkout; cloning into a per-process
// temp and renaming into place converges. The git stub does a real clone
// (local path) with a delay to widen the race window.
func TestSetupCloneRaceConverges(t *testing.T) {
	machineOnly(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git needed for the clone race")
	}
	home, src := sourceRepo(t)
	// git stub: delegate clone to real git over the local src, slowly;
	// everything else succeeds trivially (has-session fails: no tmux run).
	bin := bashStubDir(t, map[string]string{
		"git": "if [ \"$1\" = clone ]; then sleep 0.3; exec " + realGit + " clone -q --branch main " + src + " \"${@: -1}\"; fi\n" +
			"if [ \"$1\" = remote ]; then echo \"https://github.com/o/r.git\"; exit 0; fi\nexit 0\n",
		"tmux": "if [ \"$1\" = has-session ]; then exit 1; fi\nexit 0\n",
		"curl": "exit 0\n", "sha256sum": "exit 0\n",
	})
	d, setup := setupSession(t, home, bin, "id9", Vars{Repo: "o/r", Branch: "main",
		Workdir: "~/.sortie/id9/r"})
	work := filepath.Join(d, "r")
	for _, err := range racing(setup) {
		if err != nil {
			t.Fatalf("racing setup.sh: %v (loser must converge, not fail on the winner's checkout)", err)
		}
	}
	if _, err := os.Stat(filepath.Join(work, ".git")); err != nil {
		t.Fatalf("checkout missing after race: %v", err)
	}
	noCloneTemp(t, d)
}
