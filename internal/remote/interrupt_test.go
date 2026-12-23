//go:build !windows

package remote

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Ctrl-C in the attached pane signals the whole foreground process group. The profile ends, and the
// script must still record its status, keep its last output and release the cloud VM: without them
// wait reports no run and the VM stays up.
func TestInterruptRecordsStatusAndReleases(t *testing.T) {
	machineOnly(t)
	// The workload prints after the signal, so a log pipe that died with it would lose the line.
	const workload = "#!/bin/bash\ntrap 'sleep 0.2; echo cleaned; trap - INT; kill -INT $$' INT\n: > \"$HOME/up\"\nwhile :; do sleep 0.05; done\n"
	for script, args := range map[string][]string{"launch.sh": {"run"}, "run.sh": nil} {
		t.Run(script, func(t *testing.T) {
			vars := Vars{ID: "id1", Dir: "~/.sortie/id1", Workdir: "~/work", Cloud: true, Release: "~/.sortie-release"}
			home, d := sessionHome(t, vars, workload, map[string][]byte{
				".sortie/id1/launch.sh":     Launch(),
				".sortie/id1/profile":       []byte(workload),
				".sortie/id1/toolchains.sh": []byte("exit 0\n"),
			})
			cmd := exec.Command("bash", append([]string{filepath.Join(d, script)}, args...)...)
			cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			cmd.WaitDelay = 10 * time.Second
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
			waitForFile(t, filepath.Join(home, "up"))
			if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGINT); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("%s: %v", script, err)
				}
			case <-time.After(20 * time.Second):
				t.Fatalf("%s did not end after the interrupt", script)
			}
			if b, err := os.ReadFile(filepath.Join(d, "exit-code")); err != nil || string(b) != "130\n" {
				t.Errorf("exit-code = %q, %v, want 130\n%s", b, err, out.String())
			}
			if _, err := os.Stat(filepath.Join(home, ".sortie-release")); err != nil {
				t.Errorf("VM not released: %v", err)
			}
			if !strings.Contains(out.String(), "cleaned") {
				t.Errorf("output after the interrupt was lost: %q", out.String())
			}
		})
	}
}

// waitForFile polls for path, failing the test after 10s.
func waitForFile(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		}
	}
	t.Fatalf("%s never appeared", path)
}
