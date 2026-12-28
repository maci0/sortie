package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/vm"
)

func TestPrepareAgyGitRefRejectsNonGitHubOrigin(t *testing.T) {
	t.Setenv("SORTIE_EXPERIMENTAL_AGY", "1")
	work := t.TempDir()
	t.Chdir(work)
	git(t, work, "init", "-q")
	git(t, work, "remote", "add", "origin", "https://example.invalid/o/repo")
	a := &App{}
	for _, profile := range []string{remote.ProfileShell, remote.ProfileNomad} {
		f := runFlags{backend: "agy", profile: profile, rendezvous: backend.RendezvousGitRef}
		if _, err := a.prepare(t.Context(), f); err == nil || !strings.Contains(err.Error(), "needs a GitHub origin") {
			t.Errorf("%s prepare: %v", profile, err)
		}
	}
	git(t, work, "remote", "set-url", "origin", "git@github.com:o/repo.git")
	sub := filepath.Join(work, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	if repo, err := gitRefRepo(t.Context()); err != nil || repo != "o/repo" {
		t.Fatalf("GitRef repo for unset HEAD from a subdirectory = %q, %v", repo, err)
	}
}

type incompleteLaunchBackend struct{ failingBackend }

func (incompleteLaunchBackend) Provision(_ context.Context, s *session.Session, _ backend.Env) error {
	s.Agent = "sortie-1230-120000"
	return fmt.Errorf("bootstrap failed with sample-secret at https://alice:password@example.invalid/\n%w", context.Canceled)
}

func TestStartReturnsRedactedLaunchAndCleanupFailure(t *testing.T) {
	a := &App{Store: session.Store{Dir: t.TempDir()}}
	l := &launch{
		flags:   runFlags{backend: "agy", profile: remote.ProfileShell},
		backend: incompleteLaunchBackend{},
		envFile: []byte("KEY=sample-secret\n"),
	}
	s, err := a.start(t.Context(), l)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("start error = %v", err)
	}
	got := err.Error()
	for _, want := range []string{"bootstrap failed", "release agy resource " + s.Agent, "sortie rm " + s.ID, "FAKE: cleanup complete"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	for _, bad := range []string{"sample-secret", "alice:password", "\x1b", "\nFAKE"} {
		if strings.Contains(got, bad) {
			t.Errorf("found %q in %q", bad, got)
		}
	}
	saved, err := a.Store.Load(s.ID)
	if err != nil || saved.Agent != s.Agent {
		t.Fatalf("cleanup resource not retained: %v", err)
	}
	long := launchError(errors.New(strings.Repeat("x", 2*launchDiagnosticBytes)), s, l)
	if len(long.Error()) != launchDiagnosticBytes {
		t.Errorf("diagnostic size = %d", len(long.Error()))
	}
}

// An env file also holds settings such as DEBUG=1. Taking one for a secret made addresses, IDs and exit
// statuses in the error unreadable.
func TestLaunchErrorKeepsTextLikeShortSettings(t *testing.T) {
	s := &session.Session{ID: "1207-150000"}
	l := &launch{envFile: []byte("DEBUG=1\nPREFIX= \nLANG=en\nPIN=8472\n")}
	const msg = "session 1207-150000: dial 10.1.0.1:22: open the tunnel: exit status 1"
	if got := launchError(errors.New(msg+" 8472"), s, l).Error(); got != msg+" [redacted]" {
		t.Errorf("launch error = %q", got)
	}
}

func TestNomadWorkerReadyRequiresOwnRegisteredNode(t *testing.T) {
	const id = "1207-120000"
	for output, want := range map[string]bool{
		`{"ID":"node","Status":"ready","Meta":{"sortie_session_id":"1207-120000"}}`:        true,
		`{"ID":"node","Status":"initializing","Meta":{"sortie_session_id":"1207-120000"}}`: false,
		`{"Status":"ready","Meta":{"sortie_session_id":"1207-120000"}}`:                    false,
		`{"ID":"node","Status":"ready","Meta":{"sortie_session_id":"other"}}`:              false,
		"exited 1": false,
	} {
		if got := nomadWorkerReady(output, id); got != want {
			t.Errorf("nomadWorkerReady(%q) = %v, want %v", output, got, want)
		}
	}
}

func TestNomadLaunchRollsBackWhenWorkerExits(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("runs the Linux launch script")
	}
	f := newFixture(t)
	bin := t.TempDir()
	tmux := `#!/bin/sh
[ "$1" = new-session ] || exit 1
shift 8
exec "$@"
`
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(tmux), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SHELL", "/bin/true")
	flags := runFlags{backend: "ssh", host: "tester@" + f.s.Addr, profile: remote.ProfileNomad}
	b, err := backend.New("ssh", flags.options())
	if err != nil {
		t.Fatal(err)
	}
	s, err := f.app.start(t.Context(), &launch{
		flags: flags, backend: b,
		envFile:       []byte("CREDENTIAL=sample-secret\n"),
		profileScript: []byte("#!/bin/sh\necho \"RPC connection refused: $CREDENTIAL\"\nexit 7\n"),
	})
	if err == nil || !strings.Contains(err.Error(), "exited before registration (status 7)") ||
		!strings.Contains(err.Error(), "RPC connection refused") ||
		strings.Contains(err.Error()+f.err.String(), "sample-secret") {
		t.Fatalf("launch failure = %v, stderr = %s", err, f.err)
	}
	if f.app.Store.Exists(s.ID) {
		t.Fatal("rollback left the failed session in the store")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(f.remoteD), s.ID)); !os.IsNotExist(err) {
		t.Fatalf("rollback left the remote session: %v", err)
	}
}

// Rollback deletes the log, so the error must hold its last line, which names the failure.
func TestLaunchErrorKeepsEndOfProfileLog(t *testing.T) {
	f := newFixture(t)
	log := strings.Repeat("[INFO] client.fingerprint_mgr: detected "+strings.Repeat("x", 300)+"\n", 19) + "Error starting agent: no key\n"
	if err := os.WriteFile(filepath.Join(f.remoteD, "run.log"), []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	v, err := vm.Dial(t.Context(), connOf(f.s))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	failure := launchError(launchLog(v, f.s, errors.New("worker exited")), f.s, &launch{})
	msg := failure.Error()
	if !strings.HasPrefix(msg, "worker exited; recent profile log: [INFO]") || !strings.Contains(msg, "Error starting agent: no key") {
		t.Errorf("launch error = %q, want the end of the log", msg)
	}
	text := errorText(fmt.Errorf("web: %w", failure))
	if !strings.HasPrefix(text, "web: worker exited; recent profile log:\n[INFO]") || !strings.HasSuffix(text, "\nError starting agent: no key") || strings.Contains(msg, "\n") {
		t.Errorf("error text = %q, want the lines of the log", text)
	}
}

func TestStopNomadWorkerAfterProfileExec(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("matches a Linux process command line")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	s := &session.Session{ID: "1207-120000", Profile: remote.ProfileNomad}
	dir := filepath.Join(home, ".sortie", s.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, "sleep", "30")
	child.Args[0] = filepath.Join(dir, "nomad-client.hcl")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	pid := fmt.Sprint(child.Process.Pid)
	waited := make(chan error, 1)
	go func() { waited <- child.Wait() }()
	if err := os.WriteFile(filepath.Join(dir, "profile.pid"), []byte(pid), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(ctx, "sh", "-c", stopRunCmd(s)).CombinedOutput(); err != nil {
		t.Fatalf("stop: %v, %s", err, out)
	}
	if err := <-waited; err == nil || ctx.Err() != nil {
		t.Fatalf("Nomad process was not stopped using its config path: %v", err)
	}
}

// A custom script that ends in exec keeps its PID but loses the script's path, and a daemon that
// reloads on SIGHUP outlives the tmux session.
func TestStopScriptThatExecsDaemon(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads the profile's /proc entries; machines are Linux")
	}
	home, bin := t.TempDir(), t.TempDir()
	s := &session.Session{ID: "1207-120000", Profile: remote.ProfileCustom}
	dir := filepath.Join(home, ".sortie", s.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	vars := remote.Vars{ID: s.ID, Dir: "~/.sortie/" + s.ID}
	for path, body := range map[string]string{
		filepath.Join(bin, "tmux"):      "#!/bin/sh\nexit 1\n",
		filepath.Join(dir, "launch.sh"): string(remote.Launch()),
		filepath.Join(dir, "vars"):      string(vars.Render()),
		filepath.Join(dir, "profile"):   "#!/bin/sh\ntrap '' HUP\nexec sleep 60\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"HOME=" + home, "PATH=" + bin + ":/usr/bin:/bin", "SHELL=/bin/true"}
	run := exec.Command("bash", filepath.Join(dir, "launch.sh"), "run")
	run.Env = env
	if err := run.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- run.Wait() }()
	pid := 0
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		b, _ := os.ReadFile(filepath.Join(dir, "profile.pid"))
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		if b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)); strings.HasPrefix(string(b), "sleep\x00") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the script did not start its daemon")
		}
	}
	daemon, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = daemon.Kill() })
	stop := exec.Command("sh", "-c", stopRunCmd(s))
	stop.Env = env
	if out, err := stop.CombinedOutput(); err != nil {
		t.Fatalf("stop: %v, %s", err, out)
	}
	select {
	case <-ended:
	case <-time.After(15 * time.Second):
		t.Fatal("stop left the daemon running")
	}
	if b, err := os.ReadFile(filepath.Join(dir, "exit-code")); err != nil || string(b) != "143\n" {
		t.Errorf("exit-code = %q, %v; want the daemon ended by SIGTERM", b, err)
	}
}

type stalledLaunch struct {
	failingBackend
	released  bool
	remaining time.Duration
}

func (b *stalledLaunch) Provision(ctx context.Context, s *session.Session, _ backend.Env) error {
	s.Agent = "sortie-1230-120000"
	deadline, ok := ctx.Deadline()
	if !ok {
		return errors.New("missing deadline")
	}
	b.remaining = time.Until(deadline)
	if b.remaining > time.Minute {
		return errors.New("observed default deadline")
	}
	<-ctx.Done()
	return ctx.Err()
}
func (b *stalledLaunch) Release(ctx context.Context, _ *session.Session) error {
	_, bounded := ctx.Deadline()
	b.released = bounded && ctx.Err() == nil
	return ctx.Err()
}
func TestLaunchDeadlineRollsBackStalledAddress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &App{Store: session.Store{Dir: t.TempDir()}}
		b := &stalledLaunch{}
		l := &launch{flags: runFlags{backend: "agy", profile: remote.ProfileShell}, backend: b}
		if _, err := a.start(t.Context(), l); err == nil || b.remaining < 14*time.Minute || b.remaining > 15*time.Minute {
			t.Fatalf("default shell startup budget = %v, err = %v", b.remaining, err)
		}
		b.released = false
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		defer cancel()
		s, err := a.start(ctx, l)
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "timed out during SSH address discovery") || !b.released {
			t.Fatalf("release=%t error=%v", b.released, err)
		}
		if _, err := a.Store.Load(s.ID); !errors.As(err, new(session.NotFoundError)) {
			t.Fatal("session left after successful cleanup", err)
		}
	})
}

// A checkout named like a file sortie uploads beside it is refused before a machine is provisioned.
func TestRepositoryNamedLikeSessionFile(t *testing.T) {
	noGhStub(t)
	t.Setenv("SORTIE_EXPERIMENTAL_AGY", "1")
	work := t.TempDir()
	t.Chdir(work)
	git(t, work, "init", "-q", "-b", "main")
	git(t, work, "commit", "-q", "--allow-empty", "-m", "base")
	git(t, work, "remote", "add", "origin", "https://github.com/o/repo.git")
	git(t, work, "update-ref", "refs/remotes/origin/main", "HEAD")
	git(t, work, "branch", "-q", "--set-upstream-to=origin/main")
	const refusal = "session directory"
	for name, want := range map[string]bool{"env": true, "run.sh": true, "exit-code": true, "environment": false} {
		git(t, work, "remote", "set-url", "origin", "https://github.com/o/"+name+".git")
		for _, b := range []string{"ssh", "agy", "provider", "grok"} {
			f := runFlags{backend: b, host: "127.0.0.1:1", provider: "lab"}
			err := (&launch{flags: f}).checkLocal(t.Context())
			if got := err != nil && strings.Contains(err.Error(), refusal); got != (want && b != "grok") {
				t.Errorf("%s on %s: %v", name, b, err)
			}
		}
	}
}
