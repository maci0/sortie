//go:build !windows

package remote

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestProfileK0sStopResets drives the real profile_k0s.sh as root in a user and mount namespace
// with a private /run/lock, a real flock and a fake k0s on PATH.
// A stop signal (what rm sends) must end the worker and then run `k0s reset` on the profile's own
// data and kubelet dirs, since k0s leaves pod containers running when it exits. A worker that exits
// on its own keeps its exit status and is not reset.
func TestProfileK0sStopResets(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not on PATH")
	}
	script, err := filepath.Abs("profile_k0s.sh")
	if err != nil {
		t.Fatal(err)
	}
	unshare, err := exec.LookPath("unshare")
	if err != nil {
		t.Skip("unshare not on PATH")
	}
	if err := exec.Command(unshare, "-rm", "true").Run(); err != nil {
		t.Skipf("no unprivileged user and mount namespaces: %v", err)
	}
	for _, tc := range []struct {
		name      string
		signal    os.Signal
		workerRC  string // fake worker's exit status when it ends on its own
		wipe      bool   // rm deletes the session directory while the worker shuts down
		wantCode  int
		wantReset bool
	}{
		{"term", syscall.SIGTERM, "", false, 0, true},
		{"hup", syscall.SIGHUP, "", false, 0, true},
		{"rm", syscall.SIGTERM, "", true, 0, true},
		{"worker exits", nil, "3", false, 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, d, bin := t.TempDir(), filepath.Join(t.TempDir(), "session"), t.TempDir()
			if err := os.Mkdir(d, 0o700); err != nil {
				t.Fatal(err)
			}
			calls, wiped := filepath.Join(home, "calls"), filepath.Join(home, "wiped")
			k0sDir := filepath.Join(home, ".sortie", "k0s", "v1.37.3+k0s.0")
			if err := os.MkdirAll(k0sDir, 0o755); err != nil {
				t.Fatal(err)
			}
			// worker runs until TERM (exit 0) or exits with WORKER_RC. The test signals once the call
			// is logged, so everything else comes first.
			fake := map[string]string{
				filepath.Join(k0sDir, "k0s"): `if [ "$1" = worker ]; then trap 'echo stopping >"$CALLS.stop"; while [ -n "$WIPED" ] && [ ! -e "$WIPED" ]; do sleep 0.05; done; echo worker-stopped >>"$CALLS"; exit 0' TERM; fi
echo "k0s-output $1"
if [ -e /proc/self/fd/9 ]; then echo has-lock-fd >>"$CALLS"; fi
echo "$*" >>"$CALLS"
if [ "$1" = worker ]; then
  [ -n "$WORKER_RC" ] && exit "$WORKER_RC"
  while :; do sleep 0.05; done
fi`,
				filepath.Join(bin, "curl"):      `exit 1`,
				filepath.Join(bin, "sha256sum"): `exit 1`,
			}
			for path, body := range fake {
				if err := os.WriteFile(path, []byte("#!"+bash+"\n"+body+"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			for _, tool := range []string{"uname", "id", "mktemp", "mv", "sleep", "touch", "flock", "mount"} {
				p, err := exec.LookPath(tool)
				if err != nil {
					t.Skipf("%s not on PATH", tool)
				}
				if err := os.Symlink(p, filepath.Join(bin, tool)); err != nil {
					t.Fatal(err)
				}
			}
			if out, err := exec.Command("uname", "-sm").Output(); err != nil || strings.TrimSpace(string(out)) != "Linux x86_64" {
				t.Skip("the profile runs only on Linux x86_64")
			}

			cmd := exec.Command(unshare, "-rm", bash, "-c", `mount -t tmpfs tmpfs /run/lock && exec "$0" "$@"`, bash, script)
			cmd.Dir = d
			cmd.Env = []string{"HOME=" + home, "PATH=" + bin, "K0S_TOKEN=t", "CALLS=" + calls, "WORKER_RC=" + tc.workerRC}
			if tc.wipe {
				cmd.Env = append(cmd.Env, "WIPED="+wiped)
			} else {
				cmd.Env = append(cmd.Env, "WIPED=")
			}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			// Own group: cleanup kills the fake worker too, so a failed run leaves no process behind.
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			if tc.signal != nil {
				waitFor(t, calls, "worker ")
				if err := cmd.Process.Signal(tc.signal); err != nil {
					t.Fatal(err)
				}
			}
			if tc.wipe {
				waitForFile(t, calls+".stop")
				if err := os.RemoveAll(d); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(wiped, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err = <-done:
			case <-time.After(waitLimit):
				t.Fatalf("profile did not exit; stderr: %s", stderr.String())
			}
			code := 0
			if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
				code = exitErr.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if code != tc.wantCode {
				t.Errorf("exit code = %d, want %d; stderr: %s", code, tc.wantCode, stderr.String())
			}
			got, err := os.ReadFile(calls)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(got)), "\n")
			if !strings.HasPrefix(lines[0], "worker --token-file="+d+"/k0s-token --data-dir=/var/lib/k0s-sortie --kubelet-root-dir=/var/lib/kubelet-sortie-k0s") {
				t.Errorf("first call = %q, want the worker", lines[0])
			}
			wantReset := "reset --data-dir=/var/lib/k0s-sortie --kubelet-root-dir=/var/lib/kubelet-sortie-k0s"
			if tc.wantReset {
				// reset only after the worker has exited.
				if len(lines) != 3 || lines[1] != "worker-stopped" || lines[2] != wantReset {
					t.Errorf("calls = %q, want worker, worker-stopped, %q", lines, wantReset)
				}
			} else if len(lines) != 1 {
				t.Errorf("calls = %q, want only the worker", lines)
			}
			if tc.wipe {
				return // the log went with the session directory
			}
			// k0s output bypasses the profile's stdout, which rm closes.
			log, err := os.ReadFile(filepath.Join(d, "run.log"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(log), "k0s-output worker\n") || strings.Contains(string(log), "k0s-output reset") != tc.wantReset {
				t.Errorf("run.log = %q, want the worker%s output", log, map[bool]string{true: " and reset", false: ""}[tc.wantReset])
			}
		})
	}
}

// TestProfileK0sStopUsesSudoForKill checks that non-root runs signal and probe the worker
// through sudo -n so setuid-root sudo does not reject unprivileged kill with EPERM.
func TestProfileK0sStopUsesSudoForKill(t *testing.T) {
	machineOnly(t)
	home := t.TempDir()
	d := filepath.Join(home, ".sortie", "sess1")
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("profile_k0s.sh")
	if err != nil {
		t.Fatal(err)
	}
	k0sDir := filepath.Join(home, ".sortie", "k0s", pinnedVersion(t, "profile_k0s.sh", "K0S_VERSION"))
	if err := os.MkdirAll(k0sDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(k0sDir, "k0s"), []byte(`#!/bin/bash
if [ "$1" = worker ]; then
  trap 'sleep 0.1; echo worker-stopped >>"$HOME/calls"; exit 0' TERM
  echo worker-started >"$HOME/started"
  while :; do sleep 0.05; done
fi
echo "k0s $*" >>"$HOME/calls"
`), 0o755); err != nil {
		t.Fatal(err)
	}
	stub := bashStubDir(t, map[string]string{
		"id":        "echo 1000\n",
		"uname":     "echo 'Linux x86_64'\n",
		"flock":     "exit 0\n",
		"curl":      "exit 1\n",
		"sha256sum": "exit 1\n",
		"sudo": `[ "$1" = -n ] || exit 99
shift
if [ "$1" = true ] || [ "$1" = touch ]; then exit 0; fi
if [ "$1" = kill ]; then
  echo "sudo $*" >>"$HOME/sudo-kills"
  kill "${@:2}"
  exit $?
fi
exec "$@"
`,
	})
	unshare, err := exec.LookPath("unshare")
	if err != nil {
		t.Skip("unshare not on PATH")
	}
	if err := exec.Command(unshare, "-rm", "true").Run(); err != nil {
		t.Skipf("no unprivileged user and mount namespaces: %v", err)
	}
	cmd := exec.Command(unshare, "-rm", "bash", "-c", `mount -t tmpfs tmpfs /run/lock && : > /run/lock/sortie-k0s-worker.lock && exec bash "$0"`, script)
	cmd.Dir = d
	cmd.Env = []string{"HOME=" + home, "PATH=" + stub + ":/usr/bin:/bin", "K0S_TOKEN=t"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	waitForFile(t, filepath.Join(home, "started"))
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
		if err != nil {
			t.Fatalf("profile_k0s.sh failed: %v; stderr: %s", err, stderr.String())
		}
	case <-time.After(waitLimit):
		t.Fatalf("profile_k0s.sh did not exit; stderr: %s", stderr.String())
	}
	kills, err := os.ReadFile(filepath.Join(home, "sudo-kills"))
	if err != nil || !strings.Contains(string(kills), "sudo kill -TERM ") {
		t.Errorf("sudo-kills = %q (%v), want sudo kill -TERM", kills, err)
	}
	calls, err := os.ReadFile(filepath.Join(home, "calls"))
	if err != nil || !strings.Contains(string(calls), "worker-stopped\nk0s reset ") {
		t.Errorf("calls = %q (%v), want worker-stopped before k0s reset", calls, err)
	}
}

// waitFor polls path until it contains want, failing the test after waitLimit.
func waitFor(t *testing.T, path, want string) {
	t.Helper()
	deadline := time.Now().Add(waitLimit)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil && strings.Contains(string(b), want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s never contained %q", path, want)
}
