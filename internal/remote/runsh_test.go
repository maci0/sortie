package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// sessionHome lays out a session dir for a run.sh test under a fresh $HOME: $HOME/.sortie/<id>
// holds bin/gauntlet (stub), run.sh and vars (v), $HOME/work exists, and each key of files is
// written under $HOME with its parents created.
func sessionHome(t *testing.T, v Vars, stub string, files map[string][]byte) (home, dir string) {
	t.Helper()
	home = t.TempDir()
	dir = filepath.Join(home, ".sortie", v.ID)
	write := func(rel string, body []byte) {
		t.Helper()
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, body, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(".sortie", v.ID, "bin", "gauntlet"), []byte(stub))
	write(filepath.Join(".sortie", v.ID, "run.sh"), Run())
	write(filepath.Join(".sortie", v.ID, "vars"), v.Render())
	for rel, body := range files {
		write(rel, body)
	}
	if err := os.MkdirAll(filepath.Join(home, "work"), 0o755); err != nil {
		t.Fatal(err)
	}
	return home, dir
}

// runRunScript runs dir's run.sh with HOME=home, PATH=/usr/bin:/bin and env, returning its
// combined output.
func runRunScript(t *testing.T, home, dir string, env ...string) ([]byte, error) {
	t.Helper()
	cmd := exec.Command("bash", filepath.Join(dir, "run.sh"))
	cmd.Env = append([]string{"HOME=" + home, "PATH=/usr/bin:/bin"}, env...)
	return cmd.CombinedOutput()
}

// Both scripts export every env file line. The loop's own variable must not take a key a user can choose.
func TestEnvFileKeyNamedLine(t *testing.T) {
	machineOnly(t)
	const workload = "#!/bin/sh\necho \"line=$line K=$K\"\n"
	for name, argv := range map[string][]string{"gauntlet": {"run.sh"}, "profile": {"launch.sh", "run"}} {
		t.Run(name, func(t *testing.T) {
			home, d := sessionHome(t, Vars{ID: "id1", Dir: "~/.sortie/id1", Workdir: "~/work"}, workload, map[string][]byte{
				".sortie/id1/launch.sh": Launch(),
				".sortie/id1/profile":   []byte(workload),
				".sortie/id1/env":       []byte("line=red\n# note\nK=v"),
			})
			cmd := exec.Command("bash", append([]string{filepath.Join(d, argv[0])}, argv[1:]...)...)
			cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "SHELL=/bin/true"}
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "line=red K=v\n") {
				t.Errorf("%v, output %q, want line=red K=v", err, out)
			}
		})
	}
}
