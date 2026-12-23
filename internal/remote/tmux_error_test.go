package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A launch that tmux refuses must say why: the launcher shows this output, and a bare exit status 1
// hides a full process table, an unusable socket directory or a server of another version.
func TestLaunchReportsTmuxError(t *testing.T) {
	machineOnly(t)
	home, src := sourceRepo(t)
	d := filepath.Join(home, ".sortie", "idt")
	if err := os.MkdirAll(filepath.Join(d, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(src, filepath.Join(d, "r")); err != nil {
		t.Fatal(err)
	}
	stub := bashStubDir(t, map[string]string{
		"tmux": "[ \"$1\" = new-session ] && echo 'open terminal failed: no space' >&2\nexit 1\n",
		"git":  "[ \"$1\" = remote ] && echo https://github.com/o/r.git\nexit 0\n",
	})
	vars := Vars{ID: "idt", Dir: d, Repo: "o/r", Branch: "main", Workdir: "~/.sortie/idt/r"}
	for name, body := range map[string][]byte{"launch.sh": Launch(), "setup.sh": Setup(), "vars": vars.Render()} {
		if err := os.WriteFile(filepath.Join(d, name), body, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, script := range []string{"launch.sh", "setup.sh"} {
		cmd := exec.Command("bash", filepath.Join(d, script))
		cmd.Env = []string{"HOME=" + home, "PATH=" + stub + ":/usr/bin:/bin"}
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "open terminal failed: no space") {
			t.Errorf("%s: %v, output %q, want tmux's message", script, err, out)
		}
	}
}
