//go:build unix

package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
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

// The monitor of a --ttl run records the exit status and removes the session within seconds of its end,
// which is usually between two polls of wait.
func TestWaitReadsExitOfRemovedSession(t *testing.T) {
	const removed = "was removed before wait read its exit status"
	for _, tc := range []struct {
		name   string
		events []string // recorded between the two polls
		addr   string   // of the machine after them, "" if it still answers
		want   string
	}{
		{"machine answers", []string{"exited"}, "", ""},
		{"machine gone", []string{"exited"}, "127.0.0.1:1", ""},
		{"stopped after its end", []string{"exited", "stop"}, "", ""},
		{"exit of an earlier run", []string{"exited", "restart"}, "", removed},
		{"never seen to end", nil, "127.0.0.1:1", removed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := keptWorkload(t)
			waited := *f.s
			if tc.addr != "" {
				waited.Addr = tc.addr
			}
			polls := 0
			f.app.Sleep = func(context.Context, time.Duration) error {
				if polls++; polls > 1 {
					return context.Canceled
				}
				for _, action := range tc.events {
					var code *int
					if action == "exited" {
						code = new(int)
					}
					f.app.record(f.s, action, code)
				}
				return f.app.remove(t.Context(), []string{f.s.ID})
			}
			err := f.app.waitSession(t.Context(), &waited, time.Minute, false)
			if tc.want == "" && err != exitCode(0) || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) || polls != 1 {
				t.Errorf("wait = %v after %d polls", err, polls)
			}
		})
	}
}
