package remote

import (
	"os"
	"path/filepath"
	"testing"
)

// The checkout goes to the session directory under the repository's name. A repository called bin used
// to replace the uploaded gauntlet with its own tree, one called vars the session's settings.
func TestSetupKeepsSessionFilesFromRepoName(t *testing.T) {
	machineOnly(t)
	for _, repo := range []string{"bin", "vars", "env", "run.sh"} {
		t.Run(repo, func(t *testing.T) {
			home := t.TempDir()
			bin := bashStubDir(t, map[string]string{
				"git":  "if [ \"$1\" = clone ]; then mkdir -p \"${@: -1}/.git\"; fi\n[ \"$1\" = remote ] && echo https://github.com/o/" + repo + ".git\nexit 0\n",
				"tmux": "[ \"$1\" != has-session ]\n",
			})
			d, setup := setupSession(t, home, bin, "idr", Vars{Repo: "o/" + repo, Branch: "main", Workdir: "~/.sortie/idr/" + repo})
			files := []string{"bin/gauntlet", "env", "run.sh", "vars"}
			for _, name := range files[:3] {
				if err := os.WriteFile(filepath.Join(d, name), []byte("uploaded"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := setup(); err == nil {
				t.Error("setup.sh accepted a repository name that is one of the session's files")
			}
			for _, name := range files {
				if fi, err := os.Stat(filepath.Join(d, name)); err != nil || !fi.Mode().IsRegular() {
					t.Errorf("setup.sh replaced the uploaded %s: %v", name, err)
				}
			}
		})
	}
}
