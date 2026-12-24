//go:build unix

package cli

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

// controlFixture is keptWorkload with a tmux stub that runs hook, a shell command, on every has-session.
func controlFixture(t *testing.T, hook string) *fixture {
	t.Helper()
	f := keptWorkload(t)
	dir := t.TempDir()
	stub := "#!/bin/sh\ncase $1 in has-session) " + hook + "; exit 1 ;; esac\n"
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return f
}

// A reboot or SIGKILL ends an operation without its cleanup. The next one must still work.
func TestControlAfterKilledOperation(t *testing.T) {
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("needs flock")
	}
	f := controlFixture(t, `[ -e "$HOME/killed" ] || { touch "$HOME/killed"; kill -9 $PPID; }`)
	if err := f.app.control(t.Context(), f.s, "stop"); err == nil {
		t.Fatal("the killed operation succeeded")
	}
	if _, err := os.Stat(filepath.Join(f.srv.Home, "killed")); err != nil {
		t.Fatal(err)
	}
	if err := f.app.control(t.Context(), f.s, "stop"); err != nil {
		t.Errorf("stop after a killed one: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(f.remoteD, "exit-code")); err != nil || strings.TrimSpace(string(b)) != "143" {
		t.Errorf("exit-code = %q, %v", b, err)
	}
}

// Two live operations never overlap. What a restart leaves running does not keep the next one out.
func TestControlExcludesLiveOperation(t *testing.T) {
	f := controlFixture(t, `touch "$HOME/holding"; while [ ! -e "$HOME/go" ]; do sleep 0.01; done`)
	launch := "#!/bin/sh\n(while [ ! -e \"$HOME/end\" ]; do sleep 0.01; done) >/dev/null 2>&1 </dev/null &\n"
	if err := os.WriteFile(filepath.Join(f.remoteD, "launch.sh"), []byte(launch), 0o700); err != nil {
		t.Fatal(err)
	}
	touch := func(name string) {
		if err := os.WriteFile(filepath.Join(f.srv.Home, name), nil, 0o600); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { touch("go"); touch("end") })
	first := make(chan error, 1)
	go func() { first <- f.app.control(t.Context(), f.s, "restart") }()
	for {
		if _, err := os.Stat(filepath.Join(f.srv.Home, "holding")); err == nil {
			break
		}
		select {
		case err := <-first:
			t.Fatalf("restart ended early: %v", err)
		case <-time.After(5 * time.Millisecond):
		}
	}
	if err := f.app.control(t.Context(), f.s, "stop"); err == nil || !strings.Contains(err.Error(), "another stop, start or restart") {
		t.Errorf("stop during a restart: %v", err)
	}
	touch("go")
	if err := <-first; err != nil {
		t.Fatalf("restart: %v", err)
	}
	if err := f.app.control(t.Context(), f.s, "stop"); err != nil {
		t.Errorf("stop after a restart: %v", err)
	}
}

// pathWithoutFlock leaves only what control needs on PATH.
func pathWithoutFlock(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	for _, tool := range []string{"bash", "sh", "zsh", "dash", "cat", "grep", "mkdir", "mv", "rm", "rmdir", "sleep", "tmux"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			continue
		}
		if err := os.Symlink(p, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
}

// Without flock a killed operation leaves its lock directory. The error says how to go on.
func TestControlWithoutFlockNamesStaleLock(t *testing.T) {
	f := controlFixture(t, ":")
	pathWithoutFlock(t)
	lock := filepath.Join(f.remoteD, ".control")
	if err := os.Mkdir(lock, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := f.app.control(t.Context(), f.s, "stop"); err == nil || !strings.Contains(err.Error(), "remove ~/.sortie/"+f.s.ID+"/.control") {
		t.Errorf("stop beside a stale lock: %v", err)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := f.app.control(t.Context(), f.s, "stop"); err != nil {
		t.Errorf("stop: %v", err)
	}
	if _, err := os.Stat(lock); !os.IsNotExist(err) {
		t.Errorf("lock directory left: %v", err)
	}
}

// A lost connection closes stderr too, so the shell's own message raises SIGPIPE. Only bash runs an EXIT trap for
// that signal, and another shell left the lock directory behind.
func TestControlWithoutFlockAfterLostConnection(t *testing.T) {
	old := stopGrace
	t.Cleanup(func() { stopGrace = old })
	stopGrace = 0
	f := controlFixture(t, ":")
	pathWithoutFlock(t)
	startPIDFile(t, f.remoteD, exec.Command("sleep", "60"))
	if err := f.app.control(t.Context(), f.s, "stop"); err == nil || !strings.Contains(err.Error(), "profile still running") {
		t.Fatalf("stop: %v", err)
	}
	cmds := f.srv.Commands()
	for _, shell := range []string{"bash", "zsh", "dash"} {
		t.Run(shell, func(t *testing.T) {
			if _, err := exec.LookPath(shell); err != nil {
				t.Skipf("%s not installed", shell)
			}
			c := exec.Command(shell, "-c", cmds[len(cmds)-1])
			c.Dir, c.Env = f.srv.Home, []string{"HOME=" + f.srv.Home, "PATH=" + os.Getenv("PATH")}
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer w.Close()
			r.Close()
			c.Stderr = w
			if err := c.Run(); err == nil {
				t.Error("stop succeeded beside a running profile")
			}
			if err := os.Remove(filepath.Join(f.remoteD, ".control")); !os.IsNotExist(err) {
				t.Errorf("lock directory left: %v", err)
			}
		})
	}
}

// A login shell can set noclobber, which refuses > on the files an earlier operation left.
func TestControlRepeatsUnderNoclobber(t *testing.T) {
	f := controlFixture(t, ":")
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "bash"), []byte("#!/bin/sh\nexec "+bash+" -o noclobber \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for i := range 2 {
		if err := f.app.control(t.Context(), f.s, "stop"); err != nil {
			t.Errorf("stop %d: %v", i+1, err)
		}
	}
}

// A profile that outlives launch.sh becomes a child of PID 1. In a container whose PID 1 reaps nothing it stays
// a zombie, which must not count as running.
func TestStopPassesZombieProfile(t *testing.T) {
	old := stopGrace
	t.Cleanup(func() { stopGrace = old })
	stopGrace = time.Second
	f := controlFixture(t, ":")
	profile := exec.Command("sh", "-c", "exit 0")
	out, err := profile.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := profile.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = profile.Wait() })
	if _, err := io.ReadAll(out); err != nil { // the pipe closes as the process exits
		t.Fatal(err)
	}
	pid := strconv.Itoa(profile.Process.Pid)
	if err := os.WriteFile(filepath.Join(f.remoteD, "profile.pid"), []byte(pid+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.app.control(t.Context(), f.s, "stop"); err != nil {
		t.Errorf("stop: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(f.remoteD, "exit-code")); err != nil || strings.TrimSpace(string(b)) != "143" {
		t.Errorf("exit-code = %q, %v", b, err)
	}
}

// After a reboot profile.pid can name an unrelated process. Without a boot ID to tell, a live PID counts as the profile.
func TestStopPassesPIDOfAnotherBoot(t *testing.T) {
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		t.Skip("needs a boot ID")
	}
	old := stopGrace
	t.Cleanup(func() { stopGrace = old })
	stopGrace = time.Second
	for name, tc := range map[string]struct {
		boot  string
		stops bool
	}{
		"another boot": {"00000000-0000-4000-8000-000000000000\n", true},
		"this boot":    {string(boot), false},
		"no boot ID":   {"", false},
	} {
		t.Run(name, func(t *testing.T) {
			f := controlFixture(t, ":")
			done := startPIDFile(t, f.remoteD, exec.Command("sleep", "60"))
			if err := os.WriteFile(filepath.Join(f.remoteD, "profile.boot"), []byte(tc.boot), 0o600); err != nil {
				t.Fatal(err)
			}
			err := f.app.control(t.Context(), f.s, "stop")
			if tc.stops && err != nil || !tc.stops && (err == nil || !strings.Contains(err.Error(), "profile still running")) {
				t.Errorf("stop: %v, want success %v", err, tc.stops)
			}
			if _, err := os.Stat(filepath.Join(f.remoteD, "exit-code")); (err == nil) != tc.stops {
				t.Errorf("exit-code: %v, want one %v", err, tc.stops)
			}
			select {
			case err := <-done:
				t.Errorf("stop signalled the unrelated process: %v", err)
			default:
			}
		})
	}
}

// rm stops the workload before it wipes the directory. A restart in between left one running without a session.
func TestStartAndRestartYieldToRemoval(t *testing.T) {
	f := controlFixture(t, ":")
	if err := os.WriteFile(filepath.Join(f.remoteD, "launch.sh"), []byte("#!/bin/sh\ntouch \"$HOME/launched\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	op, _, err := f.app.lockOperation(f.s.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"start", "restart"} {
		if err := f.app.control(t.Context(), f.s, action); !errors.Is(err, errOperationBusy) {
			t.Errorf("%s during a removal = %v", action, err)
		}
	}
	if err := f.app.control(t.Context(), f.s, "stop"); err != nil {
		t.Errorf("stop during a removal: %v", err)
	}
	if err := f.app.Store.Remove(f.s.ID); err != nil {
		t.Fatal(err)
	}
	op.unlock()
	if err := f.app.control(t.Context(), f.s, "restart"); !errors.As(err, new(session.NotFoundError)) {
		t.Errorf("restart after a removal = %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.srv.Home, "launched")); err == nil {
		t.Error("the workload was started")
	}
}
