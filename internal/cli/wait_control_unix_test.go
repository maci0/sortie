//go:build unix

package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// A stop or restart ends the tmux session first and records the next state when the profile is down, which
// takes k0s minutes. A poll in between must not report that the run is gone.
func TestWaitDuringSlowControl(t *testing.T) {
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("needs flock")
	}
	for op, want := range map[string]exitCode{"stop": 143, "restart": 5} {
		t.Run(op, func(t *testing.T) {
			f := keptWorkload(t)
			profile := exec.Command("cat")
			stdin, err := profile.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := profile.Start(); err != nil {
				t.Fatal(err)
			}
			exited := make(chan error, 1)
			go func() { exited <- profile.Wait() }()
			for name, body := range map[string]string{
				"profile.pid": strconv.Itoa(profile.Process.Pid) + "\n",
				"launch.sh":   "#!/bin/sh\necho 5 > \"$HOME/.sortie/" + f.s.ID + "/exit-code\"\n",
			} {
				if err := os.WriteFile(filepath.Join(f.remoteD, name), []byte(body), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			done := make(chan error, 1)
			go func() { done <- f.app.control(t.Context(), f.s, op) }()
			for {
				if _, err := os.Stat(filepath.Join(f.srv.Home, "stopped")); err == nil {
					break
				}
				select {
				case err := <-done:
					t.Fatalf("%s ended early: %v", op, err)
				case <-time.After(5 * time.Millisecond):
				}
			}
			polls := 0
			f.app.Sleep = func(ctx context.Context, _ time.Duration) error {
				if polls++; polls == 1 {
					stdin.Close()
					<-exited
					if err := <-done; err != nil {
						t.Errorf("%s: %v", op, err)
					}
				}
				return ctx.Err()
			}
			if err := f.app.waitSession(t.Context(), f.s, time.Minute, false); err != want || polls != 1 {
				t.Errorf("wait during a %s = %v after %d polls, want exit status %d", op, err, polls, want)
			}
			stdin.Close()
		})
	}
}

// Without flock the lock is a directory, which a killed operation leaves behind.
func TestRunStateWithoutFlock(t *testing.T) {
	f := controlFixture(t, ":")
	bin := t.TempDir()
	for _, tool := range []string{"bash", "sh", "zsh", "cat", "find", "tmux"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			continue
		}
		if err := os.Symlink(p, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	lock := filepath.Join(f.remoteD, ".control")
	check := func(when, want string) {
		t.Helper()
		if got, err := runState(t.Context(), f.s); err != nil || got != want {
			t.Errorf("%s: %q, %v, want %s", when, got, err, want)
		}
	}
	check("no operation", "gone")
	if err := os.Mkdir(lock, 0o700); err != nil {
		t.Fatal(err)
	}
	check("during an operation", "running")
	old := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
	check("after a killed operation", "gone")
}
