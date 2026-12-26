package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// setup.sh rm -rf's WORKDIR before publishing a clone, so its guard must refuse a path that
// climbs out of the session dir, even one spelled under ~/.sortie/<id>/.
func TestSetupRefusesWorkdirWithDotDot(t *testing.T) {
	machineOnly(t)
	for _, badWorkdir := range []string{
		"~/.sortie/idw/../..",
		"~/.sortie/idw/.",
		"~/.sortie/idw/",
		"~/.sortie/idw/bin/",
	} {
		t.Run(badWorkdir, func(t *testing.T) {
			home := t.TempDir()
			d := filepath.Join(home, ".sortie", "idw")
			if err := os.MkdirAll(filepath.Join(d, "bin"), 0o755); err != nil {
				t.Fatal(err)
			}
			canary := filepath.Join(home, "keep")
			if err := os.WriteFile(canary, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			stub := "#!/bin/bash\n[ \"$1\" = has-session ] && exit 1\nexit 0\n"
			for name, body := range map[string][]byte{
				"bin/git": []byte(stub), "bin/tmux": []byte(stub), "bin/curl": []byte(stub), "bin/sha256sum": []byte(stub),
				"setup.sh": Setup(),
				"vars":     Vars{ID: "idw", Dir: d, Workdir: badWorkdir}.Render(),
			} {
				if err := os.WriteFile(filepath.Join(d, name), body, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("bash", filepath.Join(d, "setup.sh"))
			cmd.Env = []string{"HOME=" + home, "PATH=" + filepath.Join(d, "bin") + ":/usr/bin:/bin"}
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), "refusing unsafe WORKDIR") {
				t.Errorf("setup.sh with WORKDIR %s = %v, want the WORKDIR refusal:\n%s", badWorkdir, err, out)
			}
			if _, err := os.Stat(canary); err != nil {
				t.Errorf("setup.sh removed a file outside the session dir: %v", err)
			}
		})
	}
}
