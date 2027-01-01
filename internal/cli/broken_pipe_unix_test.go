//go:build unix

package cli

import (
	"bufio"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
)

// TestMainProcess is the sortie process of the tests below. A broken pipe on stdout or stderr can end a
// whole process, so they cannot call Main.
func TestMainProcess(t *testing.T) {
	if os.Getenv("SORTIE_TEST_MAIN") == "" {
		t.Skip("runs as the child of another test")
	}
	os.Exit(Main("test", flag.Args()))
}

func mainProcess(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, append([]string{"-test.run=^TestMainProcess$", "--"}, args...)...)
	cmd.Env = append(os.Environ(), "SORTIE_TEST_MAIN=1")
	if os.Getenv("XDG_STATE_HOME") == "" { // the audit log must not go to the account's own
		cmd.Env = append(cmd.Env, "XDG_STATE_HOME="+t.TempDir())
	}
	return cmd
}

// runWithoutReader runs sortie with stdout and stderr in a pipe whose reader is gone, as in "2>&1 | head -1"
// after the first line.
func runWithoutReader(t *testing.T, args ...string) *os.ProcessState {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	r.Close()
	cmd := mainProcess(t, args...)
	cmd.Stdout, cmd.Stderr = w, w
	_ = cmd.Run()
	return cmd.ProcessState
}

// fakeProvider puts sortie-provider-fake, which appends its calls to the returned file, in an empty
// environment with an SSH key.
func fakeProvider(t *testing.T, provision string) (dir, calls string) {
	t.Helper()
	dir = noGhStub(t)
	priv, _, err := newDeployKey("1207-150000")
	if err != nil {
		t.Fatal(err)
	}
	calls = filepath.Join(dir, "calls")
	for name, data := range map[string]string{
		"key":                      string(priv),
		"bin/sortie-provider-fake": "#!/bin/sh\necho \"$@\" >> '" + calls + "'\n[ \"$1\" = provision ] || exit 0\n" + provision,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("SORTIE_SSH_KEY", filepath.Join(dir, "key"))
	t.Setenv("SSH_AUTH_SOCK", "")
	t.Setenv("XDG_STATE_HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Chdir(dir)
	return dir, calls
}

func wantCalls(t *testing.T, calls, want string) {
	t.Helper()
	if b, err := os.ReadFile(calls); err != nil || string(b) != want {
		t.Errorf("provider calls = %q, %v, want %q", b, err, want)
	}
}

// Ctrl-C also ends the tee of "sortie run 2>&1 | tee log". The first message of the rollback then ended
// sortie, and the machine ran on.
func TestInterruptedLaunchRollsBackWithoutReader(t *testing.T) {
	_, calls := fakeProvider(t, "echo '{\"handle\":\"box-1\"}'\necho busy >&2\nexec sleep 60\n")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	cmd := mainProcess(t, "run", "-d", "--backend=provider", "--provider=fake", "shell")
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w.Close()
	var seen strings.Builder
	for lines := bufio.NewReader(r); !strings.Contains(seen.String(), "fake: busy\n"); {
		line, err := lines.ReadString('\n')
		seen.WriteString(line)
		if err != nil {
			t.Fatalf("the launch ended early: %v, %v\n%s", err, cmd.Wait(), &seen)
		}
	}
	r.Close()
	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	wantCalls(t, calls, "provision\nrelease box-1\n")
	if left, err := session.DefaultStore().List(); err != nil || len(left) != 0 {
		t.Errorf("sessions left: %v, %v", left, err)
	}
}

// run --rm says that the profile ended before it removes the session.
func TestRunRemovesWithoutReader(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("runs the Linux launch script")
	}
	f := newFixture(t)
	bin := t.TempDir()
	copyTestWrite(t, filepath.Join(bin, "tmux"), "#!/bin/sh\n[ \"$1\" = new-session ] || exit 1\nshift 8\nexec \"$@\"\n", 0o700)
	copyTestWrite(t, filepath.Join(bin, "job.sh"), "#!/bin/sh\ntrue\n", 0o700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SHELL", "/bin/true")
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	got := runWithoutReader(t, "run", "--rm", "--backend=ssh", "--host=tester@"+f.s.Addr, filepath.Join(bin, "job.sh"))
	if left, err := session.DefaultStore().List(); err != nil || len(left) != 0 {
		t.Errorf("%v, sessions left: %v, %v", got, left, err)
	}
	if journal, err := os.ReadDir(filepath.Join(state, "sortie", "events")); err != nil || len(journal) == 0 {
		t.Errorf("the run was never launched: %v", err)
	}
	logged := auditLines(t, &App{Store: session.DefaultStore()})
	if !slices.ContainsFunc(logged, func(e auditEntry) bool { return e.Command == "run" && e.Action == "removed" }) {
		t.Errorf("the audit log lacks the removal: %+v", logged)
	}
	if left, err := filepath.Glob(filepath.Join(filepath.Dir(f.remoteD), "*")); err != nil || len(left) != 1 || left[0] != f.remoteD {
		t.Errorf("sessions on the machine: %v, %v, want only the fixture's", left, err)
	}
}

// "rm a b | head -1" printed one ID and left the other machine running.
func TestRemoveAllWithoutReader(t *testing.T) {
	_, calls := fakeProvider(t, "")
	for i, handle := range []string{"box-1", "box-2"} {
		if err := session.DefaultStore().Save(&session.Session{
			ID: []string{"1207-120000", "1207-120001"}[i], Backend: "provider", Provider: "fake", Agent: handle,
			Profile: remote.ProfileShell, Created: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	got := runWithoutReader(t, "rm", "1207-120000", "1207-120001")
	wantCalls(t, calls, "release box-1\nrelease box-2\n")
	if left, err := session.DefaultStore().List(); err != nil || len(left) != 0 {
		t.Errorf("%v, sessions left: %v, %v", got, left, err)
	}
}

// Compose prints its results before it gives the project lock back. A lock left behind refuses every later
// command.
func TestComposeUnlocksWithoutReader(t *testing.T) {
	dir, _ := fakeProvider(t, "exit 1\n")
	copyTestWrite(t, filepath.Join(dir, "sortie.yaml"), "services:\n  worker: {profile: shell, backend: provider, provider: fake}\n", 0o600)
	got := runWithoutReader(t, "compose", "up")
	fleets, err := os.ReadDir(filepath.Join(dir, "sortie", "fleets"))
	if err != nil || len(fleets) == 0 {
		t.Fatalf("%v, compose saved no state: %v", got, err)
	}
	for _, e := range fleets {
		if strings.HasSuffix(e.Name(), ".lock") {
			t.Errorf("%v, lock left: %s", got, e.Name())
		}
	}
}
