package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestContainerProfilesDiscoverable(t *testing.T) {
	for _, name := range []string{"docker", "buildkit", "devcontainer"} {
		if script, ok := ProfileScript(name); !ok || len(script) == 0 {
			t.Errorf("missing embedded %s profile", name)
		}
	}
}

func TestDockerProfileReusesLocalDaemon(t *testing.T) {
	stub := stubDir(t, map[string]string{
		"sudo":    "[ \"$1\" = -n ] || exit 99\nshift\nexec \"$@\"",
		"dockerd": "exit 99",
		"service": "exit 99",
		"docker": `[ "${DOCKER_CONTEXT+x}" = '' ] || exit 99
[ "$1 $2 $3" = '--host unix:///var/run/docker.sock info' ] || exit 99
[ "$#" -eq 3 ] || echo 'Docker ready'`,
	})
	r := runProfile(t, "profile_docker.sh", stub, t.TempDir(), []string{"DOCKER_CONTEXT=elsewhere"}, nil)
	if r.code != 0 || !strings.Contains(r.stdout, "Docker ready") {
		t.Fatalf("docker profile = %d, %q, %q", r.code, r.stdout, r.stderr)
	}
	r = runProfile(t, "profile_docker.sh", stub, t.TempDir(), nil, []string{"unexpected"})
	if r.code != 2 || !strings.Contains(r.stderr, "usage:") {
		t.Fatalf("unexpected argument: %+v", r)
	}
}

// Debian keeps dockerd in /usr/sbin, which is not on a user's PATH over SSH. A running Docker was upgraded from
// apt there, and the profile failed where apt did.
func TestDockerProfileKeepsRunningDaemon(t *testing.T) {
	stub := stubDir(t, map[string]string{
		"sudo":    "[ \"$1\" = -n ] || exit 99\nshift\nexec \"$@\"",
		"apt-get": "echo \"$*\" >> \"$HOME/apt-calls\"\nexit 100",
		"docker":  "echo 'Docker ready'",
	})
	// A PATH with no directory that could hold the test machine's own dockerd.
	for _, tool := range []string{"bash", "env", "sleep"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(p, filepath.Join(stub, tool)); err != nil {
			t.Fatal(err)
		}
	}
	home := t.TempDir()
	cmd := exec.Command("bash", "profile_docker.sh")
	cmd.Env = []string{"HOME=" + home, "PATH=" + stub}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "Docker ready") {
		t.Errorf("docker profile: %v, %s", err, out)
	}
	if b, err := os.ReadFile(filepath.Join(home, "apt-calls")); err == nil {
		t.Errorf("apt-get ran with Docker running: %s", b)
	}
}

// Arch, Fedora and other systemd distributions have no service command, so an installed but stopped
// Docker failed there with "service: command not found".
func TestDockerProfileStartsSystemdUnit(t *testing.T) {
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		t.Skip("needs a host booted with systemd")
	}
	stub := stubDir(t, map[string]string{
		"sudo":      "[ \"$1\" = -n ] || exit 99\nshift\nexec \"$@\"",
		"dockerd":   "exit 99",
		"service":   "exit 127",
		"systemctl": "[ \"$*\" = 'start docker' ] && : > \"$HOME/started\"",
		"docker":    "[ -e \"$HOME/started\" ] && echo 'Docker ready'",
	})
	r := runProfile(t, "profile_docker.sh", stub, t.TempDir(), nil, nil)
	if r.code != 0 || !strings.Contains(r.stdout, "Docker ready") {
		t.Fatalf("docker profile = %d, %q, %q", r.code, r.stdout, r.stderr)
	}
}
