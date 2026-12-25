package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/retry"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/sshtest"
	"github.com/maci0/sortie/internal/vm"
)

// fixture: a session on an in-process SSH server whose checkout has one commit the local repo and
// origin lack, and a finished run with exit status 3.
type fixture struct {
	app      *App
	out, err *bytes.Buffer
	s        *session.Session
	local    string // local repo
	remoteD  string // ~/.sortie/ID on the server
	srv      *sshtest.Server
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// noGhStub points HOME at a temp dir, puts a failing gh first on PATH, and clears the token
// environment: an ambient GH_TOKEN (maintainer shell, CI secrets) would call api.github.com for
// real, and a real gh probes the host keyring under a temp HOME, costing its 30s tokenTimeout
// (flaky under go test). TokenCtx then fails fast with no gh, slow gh, or logged-in gh. Returns
// HOME.
func noGhStub(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	ghBin := filepath.Join(home, "bin")
	if err := os.MkdirAll(ghBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ghBin, "gh"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", ghBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return home
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	vm.SetDialSleep(nil) // dispatch leaves an earlier test's App.Sleep here, and a stub ends keepalives at once
	client := noGhStub(t)
	server, work := t.TempDir(), t.TempDir()
	// Fixture sessions carry no DeployKeyID, so rm needs no token client.
	t.Setenv("SORTIE_SSH_KEY", "")
	t.Setenv("SSH_AUTH_SOCK", "")
	// Detached maintenance can still write objects during TempDir cleanup.
	fixtureConfig := filepath.Join(work, "fixture.gitconfig")
	if err := os.WriteFile(fixtureConfig, []byte("[maintenance]\n\tautoDetach = false\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", fixtureConfig)
	srv := sshtest.Start(t, client, server)

	origin := filepath.Join(work, "origin.git")
	git(t, work, "init", "-q", "--bare", "-b", "main", origin)
	local := filepath.Join(work, "local")
	git(t, work, "clone", "-q", origin, local)
	git(t, local, "commit", "-q", "--allow-empty", "-m", "base")
	git(t, local, "push", "-q", "origin", "HEAD:main")
	base := git(t, local, "rev-parse", "HEAD")

	id := "1207-120000"
	remoteD := filepath.Join(server, ".sortie", id)
	git(t, work, "clone", "-q", origin, filepath.Join(remoteD, "repo"))
	git(t, filepath.Join(remoteD, "repo"), "commit", "-q", "--allow-empty", "-m", "made on the machine")
	for name, body := range map[string]string{"exit-code": "3\n", "run.log": "review log\n"} {
		if err := os.WriteFile(filepath.Join(remoteD, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s := &session.Session{
		ID: id, Backend: "ssh", Transport: session.TransportSSH, Addr: srv.Addr, User: "tester",
		Repo: "o/repo", Dir: local, Branch: "main", Base: base, Workdir: "~/.sortie/" + id + "/repo",
		Args: []string{"--once"}, Created: time.Now(),
	}
	f := &fixture{out: &bytes.Buffer{}, err: &bytes.Buffer{}, s: s, local: local, remoteD: remoteD, srv: srv}
	f.app = &App{Version: "test", Out: f.out, Err: f.err, Store: session.Store{Dir: filepath.Join(client, "state")}}
	if err := f.app.Store.Save(s); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) run(args ...string) error {
	f.out.Reset()
	f.err.Reset()
	return f.app.dispatch(context.Background(), args)
}

// droppedEvidence is the .dropped file rm --force saves beside the run log.
func (f *fixture) droppedEvidence(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.app.Store.Dir, "logs", f.s.ID+".dropped"))
	if err != nil {
		t.Fatalf("dropped-work evidence: %v", err)
	}
	return string(b)
}

func TestStatusWaitSSHList(t *testing.T) {
	f := newFixture(t)
	before := f.srv.Conns()
	if err := f.run("status", f.s.ID); err != nil || !strings.Contains(f.out.String(), "run      exited 3") ||
		!strings.Contains(f.out.String(), "machine  running") {
		t.Errorf("status: %v\n%s", err, f.out)
	}
	if n := f.srv.Conns() - before; n != 1 {
		t.Fatalf("status made %d connections", n)
	}
	var code exitCode
	if err := f.run("wait", "--interval", "10ms", f.s.ID); !errors.As(err, &code) || code != 3 {
		t.Errorf("wait = %v, want exit status 3", err)
	}
	if err := f.run("ssh", f.s.ID, "git", "log", "-1", "--format=%s"); err != nil || f.out.String() != "made on the machine\n" {
		t.Errorf("ssh: %v, %q", err, f.out)
	}
	if err := f.run("ls"); err != nil || !strings.Contains(f.out.String(), f.s.ID+"  gauntlet  ssh      running") {
		t.Errorf("ls: %v\n%s", err, f.out)
	}
}

// Piped ssh COMMAND must surface the remote exit status, not collapse to 1.
func TestSSHPipedExitStatus(t *testing.T) {
	f := newFixture(t)
	var code exitCode
	if err := f.run("ssh", f.s.ID, "exit 7"); !errors.As(err, &code) || code != 7 {
		t.Errorf("ssh exit 7 = %v, want exitCode 7", err)
	}
	if err := f.run("ssh", f.s.ID, "exit 0"); err != nil {
		t.Errorf("ssh exit 0 = %v, want nil", err)
	}
}

// exec runs COMMAND like ssh, accepts ID -- COMMAND, and refuses to open a shell.
func TestExec(t *testing.T) {
	f := newFixture(t)
	var code exitCode
	if err := f.run("exec", f.s.ID, "--", "exit", "7"); !errors.As(err, &code) || code != 7 {
		t.Errorf("exec ID -- exit 7 = %v, want exitCode 7", err)
	}
	if err := f.run("exec", f.s.ID, "echo hi"); err != nil || !strings.Contains(f.out.String(), "hi") {
		t.Errorf("exec echo = %v, %q", err, f.out)
	}
	for _, args := range [][]string{{"exec"}, {"exec", f.s.ID}, {"exec", f.s.ID, "--"}, {"exec", f.s.ID, ""}, {"exec", f.s.ID, "--", " ", ""}} {
		if err := f.run(args...); err == nil || !strings.Contains(err.Error(), "COMMAND required") {
			t.Errorf("%q = %v, want COMMAND required", args, err)
		}
	}
}

func TestPullThenRemove(t *testing.T) {
	f := newFixture(t)
	if err := f.run("rm", f.s.ID); err == nil || !strings.Contains(err.Error(), "neither on GitHub nor pulled") || strings.Contains(err.Error(), "made on the machine") {
		t.Fatalf("rm with unpulled work = %v, want a count-only refusal (no commit subjects in a shareable error)", err)
	}
	if !f.app.Store.Exists(f.s.ID) {
		t.Fatal("refused rm forgot the session")
	}
	if err := f.run("pull", f.s.ID); err != nil || !strings.Contains(f.out.String(), "sortie-"+f.s.ID+"/main made on the machine") {
		t.Fatalf("pull: %v\n%s%s", err, f.out, f.err)
	}
	if err := f.run("pull", f.s.ID); err != nil {
		t.Errorf("second pull: %v", err)
	}
	if err := f.run("rm", f.s.ID); err != nil {
		t.Fatalf("rm after pull: %v\n%s", err, f.err)
	}
	if f.app.Store.Exists(f.s.ID) {
		t.Error("rm kept the session")
	}
	if _, err := os.Stat(f.remoteD); err == nil {
		t.Error("rm left the session directory on the server")
	}
	if b, err := os.ReadFile(filepath.Join(f.app.Store.Dir, "logs", f.s.ID+".log")); err != nil || string(b) != "review log\n" {
		t.Errorf("saved log %q, %v", b, err)
	}
}

func TestPullNothingNew(t *testing.T) {
	f := newFixture(t)
	f.s.Base = git(t, filepath.Join(f.remoteD, "repo"), "rev-parse", "HEAD")
	if err := f.app.Store.Save(f.s); err != nil {
		t.Fatal(err)
	}
	if err := f.run("pull", f.s.ID); err != nil || !strings.Contains(f.err.String(), "no new commits") {
		t.Errorf("pull: %v, %q", err, f.err)
	}
}

// When the unpushed-work check errors (here the remote checkout is a file, not
// a repo), rm refuses and leaves the machine untouched.
func TestRemoveFailsClosedWhenCheckFails(t *testing.T) {
	f := newFixture(t)
	repo := filepath.Join(f.remoteD, "repo")
	if err := os.RemoveAll(repo); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(repo, []byte("not a repo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := f.run("rm", f.s.ID)
	if err == nil || !strings.Contains(err.Error(), "check the machine") {
		t.Fatalf("rm with a failing worktree check = %v, want a refusal naming the check", err)
	}
	if !f.app.Store.Exists(f.s.ID) {
		t.Error("refused rm forgot the session")
	}
	if _, err := os.Stat(f.remoteD); err != nil {
		t.Errorf("refused rm wiped the session directory: %v", err)
	}
	if err := f.run("rm", "--force", f.s.ID); err != nil {
		t.Fatalf("rm --force after refused rm: %v", err)
	}
}

func TestRemoveForce(t *testing.T) {
	f := newFixture(t)
	if err := f.run("rm", "--force", f.s.ID); err != nil {
		t.Fatalf("rm --force: %v", err)
	}
	if _, err := os.Stat(f.remoteD); err == nil || f.app.Store.Exists(f.s.ID) {
		t.Error("rm --force left state behind")
	}
}

func TestRemoveUnreachableServer(t *testing.T) {
	f := newFixture(t)
	// Production dial retries ~30s; vm.DialRetry fails fast.
	oldDial := vm.DialRetry
	vm.DialRetry = retry.Policy{Attempts: 1, Base: time.Millisecond, Max: time.Millisecond}
	defer func() { vm.DialRetry = oldDial }()
	f.s.Addr = "127.0.0.1:1" // nothing listens
	if err := f.app.Store.Save(f.s); err != nil {
		t.Fatal(err)
	}
	// rm probes with a 1-minute-timeout Dial (5 retries, ~30s backoff); a short context cuts
	// that and still proves the refusal keeps the session.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := f.app.dispatch(ctx, []string{"rm", f.s.ID}); err == nil || !f.app.Store.Exists(f.s.ID) {
		t.Errorf("rm of an unreachable server = %v; want a refusal that keeps the session", err)
	}
}

func TestPullUncommittedWork(t *testing.T) {
	f := newFixture(t)
	repo := filepath.Join(f.remoteD, "repo")
	if err := os.WriteFile(filepath.Join(repo, "new.md"), []byte("fixed docs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.run("pull", f.s.ID); err != nil {
		t.Fatalf("pull: %v\n%s", err, f.err)
	}
	if got := git(t, f.local, "show", "sortie-"+f.s.ID+"/wip:new.md"); got != "fixed docs" {
		t.Errorf("wip new.md = %q", got)
	}
	if st := git(t, repo, "status", "--porcelain"); st != "?? new.md" {
		t.Errorf("pull changed the machine's checkout: status %q", st)
	}
	if err := os.WriteFile(filepath.Join(repo, "new.md"), []byte("edited after pull\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.run("rm", f.s.ID); err == nil || !strings.Contains(err.Error(), "neither on GitHub nor pulled") {
		t.Fatalf("rm with work changed since pull = %v, want a refusal", err)
	}
	if err := f.run("pull", f.s.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.run("rm", f.s.ID); err != nil {
		t.Errorf("rm after the second pull: %v", err)
	}
}

// ls shows the versions installed on a running machine, not only the launch versions,
// and records them so the session keeps them once the machine stops. Output that is
// not two version lines leaves the recorded versions alone.
func TestListReadsInstalledVersions(t *testing.T) {
	f := newFixture(t)
	f.s.GauntletVersion, f.s.MicroagentVersion = "v1.54.1", "v0.34.1"
	if err := f.app.Store.Save(f.s); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(f.remoteD, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("gauntlet", "echo 'gauntlet 1.55.0'")
	write("microagent", "echo 'microagent 0.35.0'")
	if err := f.run("ls"); err != nil {
		t.Fatal(err)
	}
	// The version refresh rides the status probe's connection: one dial
	// per running ssh row, not probe + Dial.
	{
		client, server := t.TempDir(), t.TempDir()
		t.Setenv("HOME", client)
		t.Setenv("SORTIE_SSH_KEY", "")
		t.Setenv("SSH_AUTH_SOCK", "")
		probeSrv := sshtest.Start(t, client, server)
		probeSess := &session.Session{ID: "1207-150001", Backend: "ssh", Transport: session.TransportSSH, Addr: probeSrv.Addr, User: "tester", Repo: "o/r", Branch: "main", Dir: t.TempDir(), Workdir: "~/.sortie/1207-150001/r"}
		if err := f.app.Store.Save(probeSess); err != nil {
			t.Fatal(err)
		}
		before := probeSrv.Conns()
		_ = f.run("ls")
		if d := probeSrv.Conns() - before; d != 1 {
			t.Fatalf("ls dialed its server %d times for one running ssh session, want 1 (probe + refresh share one connection)", d)
		}
		if err := f.app.Store.Remove(probeSess.ID); err != nil {
			t.Fatal(err)
		}
	}
	if !strings.Contains(f.out.String(), "v1.55.0") || !strings.Contains(f.out.String(), "v0.35.0") {
		t.Fatalf("ls did not show the installed versions:\n%s", f.out)
	}
	got, err := f.app.Store.Load(f.s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.GauntletVersion != "v1.55.0" || got.MicroagentVersion != "v0.35.0" {
		t.Fatalf("recorded %s %s, want v1.55.0 v0.35.0", got.GauntletVersion, got.MicroagentVersion)
	}

	write("gauntlet", "echo 'gauntlet 1.56.0;rm'")
	if err := f.run("ls"); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.app.Store.Load(f.s.ID); got.GauntletVersion != "v1.55.0" {
		t.Fatalf("a malformed version replaced the recorded one: %s", got.GauntletVersion)
	}
}

func TestNoGauntletSSH(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	t.Setenv("MICROAGENT_CONFIG", "unused-relative-config")
	if err := f.run("run", "--detach", "--backend=ssh", "--host=tester@"+f.s.Addr, "shell"); err != nil {
		t.Fatal(err)
	}
	all, err := f.app.Store.List()
	if err != nil || len(all) != 2 || all[0].Profile != "shell" || all[0].Workdir != "" {
		t.Fatalf("sessions = %+v, err = %v", all, err)
	}
	id := all[0].ID
	if err := f.run("ssh", id, `test "$(pwd -P)" = "$(cd && pwd -P)" && echo ready`); err != nil || f.out.String() != "ready\n" {
		t.Fatalf("ssh: %v, output %q", err, f.out.String())
	}
	if err := f.run("wait", id); err == nil || !strings.Contains(err.Error(), "runs no profile") {
		t.Fatalf("wait: %v", err)
	}
	if err := f.run("rm", id); err != nil || f.app.Store.Exists(id) {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Stat(f.remoteD); err != nil {
		t.Fatal(err)
	}
}

func TestWaitSharesConnectionAcrossPolls(t *testing.T) {
	f := newFixture(t)
	exit := filepath.Join(f.remoteD, "exit-code")
	if err := os.Remove(exit); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	stub := "#!/bin/sh\necho 7 > \"$HOME/.sortie/" + f.s.ID + "/exit-code\"\n"
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(stub), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	before := f.srv.Conns()
	beforeCmds := len(f.srv.Commands())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := f.app.waitSession(ctx, f.s, 10*time.Millisecond, false); err != exitCode(7) {
		t.Fatalf("wait = %v", err)
	}
	if n := f.srv.Conns() - before; n != 1 {
		t.Fatalf("two polls made %d connections", n)
	}
	if n := len(f.srv.Commands()) - beforeCmds; n != 1 {
		t.Fatalf("two polls ran %d commands", n)
	}
}
