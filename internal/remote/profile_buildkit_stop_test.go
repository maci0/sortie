//go:build !windows

package remote

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// buildctl-daemonless.sh is the container's first process and ignores the signals the Docker client
// forwards, so a stopped session kept building in a privileged container. The stub container ends only
// on docker kill. rm sends TERM, then closes the pane, whose HUP can end the first docker kill early.
// Rarely the HUP also fails the wait inside the TERM trap. An exported wait function does so every time.
func TestBuildKitProfileStopKillsContainer(t *testing.T) {
	machineOnly(t)
	for _, tc := range []struct {
		name string
		stop func(pid int) error
		code int
		env  []string
	}{
		{"rm", func(pid int) error {
			if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
				return err
			}
			return syscall.Kill(-pid, syscall.SIGHUP)
		}, 143, nil},
		{"interrupted wait", func(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }, 143,
			[]string{`BASH_FUNC_wait%%=() { builtin wait "$@"; [ $# -gt 0 ] || return 129; }`}},
		{"ctrl-c", func(pid int) error { return syscall.Kill(-pid, syscall.SIGINT) }, 130, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			d := filepath.Join(home, ".sortie", "sess1")
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
			script, ok := ProfileScript("buildkit")
			if !ok {
				t.Fatal("no buildkit script")
			}
			if err := os.WriteFile(filepath.Join(d, "profile"), script, 0o700); err != nil {
				t.Fatal(err)
			}
			// The client outlives every forwarded signal while its container runs.
			stub := bashStubDir(t, map[string]string{"docker": `shift 2
case $1 in
  info) exit 0 ;;
  run)
    trap : HUP INT TERM
    echo "$4" > "$HOME/container.tmp"
    mv "$HOME/container.tmp" "$HOME/container"
    while [ -e "$HOME/container" ]; do sleep 0.05; done
    exit 137 ;;
  kill)
    sleep 0.3
    [ "$(cat "$HOME/container")" = "$2" ] && rm "$HOME/container" ;;
esac
`})
			cmd := exec.Command("bash", filepath.Join(d, "profile"), "--frontend", "dockerfile.v0")
			cmd.Dir = d
			cmd.Env = append([]string{"HOME=" + home, "PATH=" + stub + ":/usr/bin:/bin"}, tc.env...)
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
			container := filepath.Join(home, "container")
			waitForFile(t, container)
			if b, err := os.ReadFile(container); err != nil || !strings.HasPrefix(string(b), "sortie-buildkit-sess1-") {
				t.Errorf("container name %q, %v", b, err)
			}
			if err := tc.stop(cmd.Process.Pid); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != tc.code {
					t.Errorf("profile ended with %v, want exit %d", err, tc.code)
				}
			case <-time.After(waitLimit):
				t.Error("profile still running after the stop")
			}
			if _, err := os.Stat(container); err == nil {
				t.Error("the container is still building")
			}
		})
	}
}
