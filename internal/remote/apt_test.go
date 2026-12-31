package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var aptHelper = regexp.MustCompile(`(?ms)^( *)apt_get\(\) \{\n.*?^ *\}\n`)

// The scripts run alone, so each has its own copy of apt_get.
func TestAptHelperCopiesAgree(t *testing.T) {
	var first string
	for _, name := range []string{"profile_docker.sh", "profile_ghrunner.sh", "profile_gust.sh", "profile_nomad.sh", "toolchains.sh"} {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		m := aptHelper.FindSubmatch(b)
		if m == nil {
			t.Fatalf("%s has no apt_get", name)
		}
		body := strings.ReplaceAll("\n"+string(m[0]), "\n"+string(m[1]), "\n")
		if first == "" {
			first = body
		}
		if body != first {
			t.Errorf("apt_get in %s differs:\n%s", name, body)
		}
	}
}

// A new Ubuntu or Debian machine updates itself, and apt then failed at once.
func TestAptWaitsForLocks(t *testing.T) {
	machineOnly(t)
	b, err := os.ReadFile("profile_nomad.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, message, calls string }{
		{"locked", "E: Could not get lock /var/lib/apt/lists/lock. It is held by process 7 (apt-get)", "3"},
		{"other failure", "E: Unable to locate package unzip", "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			stub := stubDir(t, map[string]string{
				"sleep":   "exit 0",
				"apt-get": "echo x >> \"$HOME/calls\"\n[ \"$(wc -l < \"$HOME/calls\")\" -lt 3 ] || exit 0\necho '" + tc.message + "' >&2\nexit 100",
			})
			cmd := exec.Command("bash", "-c", "set -euo pipefail\nroot=(env)\n"+string(aptHelper.Find(b))+"apt_get update")
			cmd.Env = []string{"HOME=" + home, "PATH=" + stub + ":/usr/bin:/bin"}
			out, err := cmd.CombinedOutput()
			if (err == nil) != (tc.calls == "3") || (tc.calls == "1") != strings.Contains(string(out), tc.message) {
				t.Errorf("apt_get = %v\n%s", err, out)
			}
			calls, err := os.ReadFile(filepath.Join(home, "calls"))
			if err != nil || strings.Count(string(calls), "x") != int(tc.calls[0]-'0') {
				t.Errorf("apt-get calls %q, %v, want %s", calls, err, tc.calls)
			}
		})
	}
}
