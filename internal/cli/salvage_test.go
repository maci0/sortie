package cli

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/vm"
)

// Plain rm refuses a detached commit and stashes, which no branch names, and pull saves them.
func TestDetachedAndStashedWorkIsSalvaged(t *testing.T) {
	f := newFixture(t)
	repo := filepath.Join(f.remoteD, "repo")
	git(t, repo, "push", "-q", "origin", "HEAD:main")
	git(t, repo, "fetch", "-q", "origin")
	git(t, f.local, "fetch", "-q", "origin")
	git(t, repo, "checkout", "-q", "--detach")
	git(t, repo, "commit", "-q", "--allow-empty", "-m", "detached work")
	for _, name := range []string{"first", "second"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		git(t, repo, "stash", "push", "-q", "--include-untracked")
	}
	if err := f.run("rm", f.s.ID); err == nil || !strings.Contains(err.Error(), "neither on GitHub nor pulled") {
		t.Fatalf("rm = %v, want a refusal", err)
	}
	if err := f.run("pull", f.s.ID); err != nil {
		t.Fatalf("pull: %v\n%s", err, f.err)
	}
	ns := "sortie-" + f.s.ID + "/"
	if got := git(t, f.local, "log", "-1", "--format=%s", ns+"detached"); got != "detached work" {
		t.Errorf("detached = %q", got)
	}
	// Untracked files are the stash commit's third parent.
	for ref, name := range map[string]string{"stash/0": "second", "stash/1": "first"} {
		if got := git(t, f.local, "show", ns+ref+"^3:"+name); got != name {
			t.Errorf("%s = %q", ref, got)
		}
	}
	if err := f.run("rm", f.s.ID); err != nil {
		t.Fatalf("rm after pull: %v", err)
	}
}

// Gauntlet's --jobs-target parks what it landed on a ref of its own while the checkout is on that branch, and
// a tag can be all that names a commit. Plain rm refuses both, and pull saves them.
func TestWorkOutsideBranchesIsSalvaged(t *testing.T) {
	for name, ref := range map[string]string{
		"parked landing": "refs/gauntlet/jobs-target/main",
		"tag":            "refs/tags/backup/one",
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			repo := filepath.Join(f.remoteD, "repo")
			git(t, repo, "update-ref", ref, "HEAD")
			git(t, repo, "reset", "-q", "--hard", f.s.Base)
			if err := f.run("rm", f.s.ID); err == nil || !strings.Contains(err.Error(), "neither on GitHub nor pulled") {
				t.Fatalf("rm = %v, want a refusal", err)
			}
			// A branch may have the name pull uses.
			git(t, repo, "branch", "ref", ref)
			if err := f.run("pull", f.s.ID); err != nil {
				t.Fatalf("pull: %v\n%s", err, f.err)
			}
			ns := "refs/remotes/sortie-" + f.s.ID + "/"
			if got := git(t, f.local, "log", "-1", "--format=%s", ns+"sortie-ref/"+strings.TrimPrefix(ref, "refs/")); got != "made on the machine" {
				t.Errorf("pulled commit = %q", got)
			}
			if err := f.run("rm", f.s.ID); err != nil {
				t.Fatalf("rm after pull: %v", err)
			}
		})
	}
}

// A clone brings the server's tags, also those on no branch, which nobody has to save.
func TestRemoveIgnoresTagsOfTheServer(t *testing.T) {
	f := newFixture(t)
	repo := filepath.Join(f.remoteD, "repo")
	git(t, repo, "reset", "-q", "--hard", f.s.Base)
	t.Setenv("GIT_COMMITTER_DATE", f.s.Created.AddDate(0, -1, 0).Format(time.RFC3339))
	git(t, repo, "commit", "-q", "--allow-empty", "-m", "release")
	git(t, repo, "tag", "-a", "-m", "release", "v1")
	git(t, repo, "tag", "v1-light")
	git(t, repo, "tag", "tree", "HEAD^{tree}")
	git(t, repo, "reset", "-q", "--hard", f.s.Base)
	if err := f.run("pull", f.s.ID); err != nil || !strings.Contains(f.err.String(), "no new commits") {
		t.Fatalf("pull = %v\n%s", err, f.err)
	}
	if err := f.run("rm", f.s.ID); err != nil {
		t.Fatalf("rm = %v", err)
	}
}

func TestPullKeepsSnapshotsClearOfBranches(t *testing.T) {
	for _, branch := range []string{"wip", "wip/parser"} {
		t.Run(branch, func(t *testing.T) {
			f := newFixture(t)
			repo := filepath.Join(f.remoteD, "repo")
			git(t, repo, "checkout", "-q", "-b", branch)
			if err := os.WriteFile(filepath.Join(repo, "new.md"), []byte("dirty"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := f.run("pull", f.s.ID); err != nil {
				t.Fatalf("pull: %v\n%s", err, f.err)
			}
			ns := "sortie-" + f.s.ID + "/"
			if got := git(t, f.local, "show", ns+"sortie-wip:new.md"); got != "dirty" {
				t.Errorf("snapshot = %q", got)
			}
			if got := git(t, f.local, "log", "-1", "--format=%s", ns+branch); got != "made on the machine" {
				t.Errorf("branch = %q", got)
			}
		})
	}
}

func TestCommonGitDirOfLinkedWorktree(t *testing.T) {
	f := newFixture(t)
	linked := filepath.Join(t.TempDir(), "linked")
	git(t, f.local, "worktree", "add", "-q", "--detach", linked)
	want, err := filepath.EvalSymlinks(filepath.Join(f.local, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{f.local, linked} {
		got, err := commonGitDir(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		if got, err = filepath.EvalSymlinks(got); err != nil || got != want {
			t.Errorf("commonGitDir(%s) = %q, %v, want %q", dir, got, err, want)
		}
	}
}

// A second link to a file downloads as a regular file.
func TestCopyDownloadsHardLinks(t *testing.T) {
	if out, err := exec.Command("tar", "--hard-dereference", "--version").CombinedOutput(); err != nil {
		t.Skipf("needs GNU tar: %s", out)
	}
	f := newFixture(t)
	src := filepath.Join(f.srv.Home, "tree")
	if err := os.Mkdir(src, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a"), []byte("same"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(src, "a"), filepath.Join(src, "b")); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "out")
	if err := f.run("cp", "-r", f.s.ID+":~/tree", dst); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b"} {
		if b, err := os.ReadFile(filepath.Join(dst, name)); err != nil || string(b) != "same" {
			t.Errorf("%s = %q, %v", name, b, err)
		}
	}
}

// The wipe falls back to sudo for files only root can remove. A cloud machine is released even
// when both fail.
func TestRemoveSessionCmdRootOwnedFiles(t *testing.T) {
	home, bin := t.TempDir(), t.TempDir()
	s := &session.Session{ID: "1207-150000"}
	d := filepath.Join(home, ".sortie", s.ID)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := func(cloud bool) error {
		c := exec.Command("sh", "-c", removeSessionCmd(s, cloud))
		c.Env = []string{"HOME=" + home, "PATH=" + bin + ":/usr/bin:/bin"}
		return c.Run()
	}
	write("rm", "exit 1\n")
	write("sudo", "exit 1\n")
	if run(false) == nil {
		t.Error("a failed wipe reported success on a kept machine")
	}
	if err := run(true); err != nil {
		t.Errorf("a failed wipe kept the cloud machine: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".sortie-release")); err != nil {
		t.Error("no release marker")
	}
	write("sudo", "[ \"$1 $2\" = '-n rm' ] && shift 2 && exec /bin/rm \"$@\"\n")
	if err := run(false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d); err == nil {
		t.Error("session directory left behind")
	}
}

// failingWipe makes rm -rf fail on the machine as it does on a container's root-owned directories, with a
// sudo that asks for a password.
func failingWipe(t *testing.T) (bin string) {
	t.Helper()
	bin = t.TempDir()
	for name, body := range map[string]string{
		"rm":   "[ \"$1\" = -rf ] || exec /bin/rm \"$@\"\nexit 1\n",
		"sudo": "echo 'sudo: a password is required' >&2\nexit 1\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return bin
}

// A provider's release deletes the machine and its files, so a failed wipe must not keep it running.
func TestRemoveReleasesProviderMachineAfterFailedWipe(t *testing.T) {
	f := newFixture(t)
	bin := failingWipe(t)
	calls := filepath.Join(bin, "calls")
	if err := os.WriteFile(filepath.Join(bin, backend.ProviderBinary("lab")), []byte("#!/bin/sh\necho \"$*\" >> \""+calls+"\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.s.Backend, f.s.Provider, f.s.Agent = "provider", "lab", "vm-1"
	f.s.Profile, f.s.Repo, f.s.Branch, f.s.Base, f.s.Workdir = "bench", "", "", "", ""
	if err := f.app.Store.Save(f.s); err != nil {
		t.Fatal(err)
	}
	if err := f.run("rm", f.s.ID); err != nil || f.app.Store.Exists(f.s.ID) {
		t.Errorf("rm = %v, session kept: %t", err, f.app.Store.Exists(f.s.ID))
	}
	if b, _ := os.ReadFile(calls); string(b) != "release vm-1\n" {
		t.Errorf("provider calls = %q, want one release", b)
	}
}

// A server that is kept needs its files removed by hand, so the error names the directory and why sudo failed.
func TestRemoveNamesDirectoryItCannotWipe(t *testing.T) {
	f := newFixture(t)
	failingWipe(t)
	err := f.run("rm", "--force", f.s.ID)
	if err == nil || !strings.Contains(err.Error(), "~/.sortie/"+f.s.ID) || !strings.Contains(err.Error(), "sudo: a password is required") {
		t.Errorf("rm = %v, want the directory and the sudo reason", err)
	}
	if !f.app.Store.Exists(f.s.ID) {
		t.Error("session forgotten with its files still on the server")
	}
}

// wait rides out a short outage however fast it polls, and a run with a deadline any outage.
func TestWaitOutage(t *testing.T) {
	f := newFixture(t)
	f.s.Addr = "127.0.0.1:1" // nothing listens
	now := time.Now()
	f.app.Now = func() time.Time { return now }
	polls := 0
	f.app.Sleep = func(_ context.Context, d time.Duration) error { polls++; now = now.Add(d); return nil }
	err := f.app.waitSession(t.Context(), f.s, 10*time.Second, false)
	if err == nil || !strings.Contains(err.Error(), "in a row") || polls != 30 {
		t.Errorf("gave up after %d polls: %v", polls, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Hour)
	defer cancel()
	polls = 0
	f.app.Sleep = func(context.Context, time.Duration) error {
		if polls++; polls == 100 {
			cancel()
			return ctx.Err()
		}
		now = now.Add(time.Minute)
		return nil
	}
	if err := f.app.waitSession(ctx, f.s, time.Minute, false); err != context.Canceled {
		t.Errorf("with a deadline: gave up after %d polls: %v", polls, err)
	}
	// The deadline passes while the computer sleeps. Its network can take a moment after that.
	ctx, cancel = context.WithTimeout(t.Context(), time.Hour)
	defer cancel()
	var slept time.Duration
	f.app.Now = func() time.Time { return asleep(t, time.Now(), slept) }
	polls = 0
	f.app.Sleep = func(context.Context, time.Duration) error {
		slept = 2 * time.Hour
		if polls++; polls == 100 {
			cancel()
		}
		return ctx.Err()
	}
	if err := f.app.waitSession(ctx, f.s, time.Minute, false); err != context.DeadlineExceeded || polls != waitMisses-1 {
		t.Errorf("with a deadline that passed asleep: gave up after %d polls: %v", polls, err)
	}
}

type releaseSpy struct {
	backend.Backend
	err    error
	called bool
}

func (*releaseSpy) Cloud() bool { return false }
func (b *releaseSpy) Release(ctx context.Context, _ *session.Session) error {
	b.called, b.err = true, ctx.Err()
	return nil
}

// A machine that accepts TCP and then says nothing must still be released.
func TestRollbackReleasesSilentMachine(t *testing.T) {
	f := newFixture(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	old := rollbackTimeout
	rollbackTimeout = 600 * time.Millisecond
	defer func() { rollbackTimeout = old }()
	f.s.Addr, f.s.Profile, f.s.HostKey = ln.Addr().String(), "bench", ""
	known := filepath.Join(os.Getenv("HOME"), ".ssh", "known_hosts")
	b, err := os.ReadFile(known)
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(f.s.Addr)
	_, key, _ := strings.Cut(string(b), " ")
	if err := os.WriteFile(known, []byte("[127.0.0.1]:"+port+" "+key), 0o600); err != nil {
		t.Fatal(err)
	}
	spy := &releaseSpy{}
	if err := f.app.rollback(&operationJournal{phase: opSetup}, f.s, &launch{backend: spy}); err == nil {
		t.Error("the failed wipe was not reported")
	}
	if !spy.called || spy.err != nil {
		t.Errorf("release called %v with context error %v", spy.called, spy.err)
	}
}

func TestHistorySkipsInvalidRecord(t *testing.T) {
	f := newFixture(t)
	f.app.record(f.s, "started", nil)
	if err := os.WriteFile(filepath.Join(f.app.Store.Dir, "events", "0.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.run("history"); err != nil || !strings.Contains(f.out.String(), "started") || !strings.Contains(f.err.String(), "invalid event record 0.json") {
		t.Errorf("history: %v\n%s%s", err, f.out, f.err)
	}
}

// A stage left by a cancelled upload is removed over a new connection.
func TestCleanupRedialsClosedConnection(t *testing.T) {
	f := newFixture(t)
	v, err := vm.Dial(t.Context(), connOf(f.s))
	if err != nil {
		t.Fatal(err)
	}
	v.Close()
	left := filepath.Join(f.srv.Home, "left")
	if err := os.WriteFile(left, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := v.CleanupCtx(t.Context(), "rm ~/left"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(left); err == nil {
		t.Error("file left behind")
	}
}

// Work in linked worktrees, wherever they are, is refused by plain rm and saved by pull.
func TestLinkedWorktreeWorkIsSalvaged(t *testing.T) {
	f := newFixture(t)
	repo := filepath.Join(f.remoteD, "repo")
	git(t, repo, "push", "-q", "origin", "HEAD:main")
	git(t, repo, "fetch", "-q", "origin")
	git(t, f.local, "fetch", "-q", "origin")
	outside := filepath.Join(t.TempDir(), "it's here", "topic-tree")
	detached := filepath.Join(f.remoteD, "detached")
	gone := filepath.Join(f.remoteD, "gone")
	git(t, repo, "worktree", "add", "-q", "-b", "topic", outside)
	git(t, repo, "worktree", "add", "-q", "--detach", detached)
	git(t, repo, "worktree", "add", "-q", "--detach", gone)
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "draft"), []byte("dirty"), 0o600); err != nil {
		t.Fatal(err)
	}
	refused := func(when string) {
		t.Helper()
		if err := f.run("rm", f.s.ID); err == nil || !strings.Contains(err.Error(), "1 line(s) of work that is neither on GitHub nor pulled") {
			t.Fatalf("rm with %s = %v, want a refusal", when, err)
		}
	}
	refused("uncommitted work")
	if err := os.Rename(filepath.Join(outside, "draft"), filepath.Join(f.remoteD, "draft")); err != nil {
		t.Fatal(err)
	}
	git(t, detached, "commit", "-q", "--allow-empty", "-m", "detached in worktree")
	refused("a detached commit")
	if err := os.Rename(filepath.Join(f.remoteD, "draft"), filepath.Join(outside, "draft")); err != nil {
		t.Fatal(err)
	}
	if err := f.run("pull", f.s.ID); err != nil {
		t.Fatalf("pull: %v\n%s", err, f.err)
	}
	ns := "sortie-" + f.s.ID + "/worktree/"
	if got := git(t, f.local, "show", ns+"topic-tree:draft"); got != "dirty" {
		t.Errorf("draft = %q", got)
	}
	if got := git(t, f.local, "log", "-1", "--format=%s", ns+"detached"); got != "detached in worktree" {
		t.Errorf("detached = %q", got)
	}
	if got := git(t, outside, "status", "--porcelain"); got != "?? draft" {
		t.Errorf("pull changed the worktree: %q", got)
	}
	if err := f.run("rm", f.s.ID); err != nil {
		t.Fatalf("rm after pull: %v", err)
	}
}

func TestWorkCheckLinesSkipsEveryMarker(t *testing.T) {
	sha := strings.Repeat("a", 40)
	out := sha + " uncommitted changes\n" + sha + " uncommitted changes\n" + sha + " first\n" + sha + " uncommitted changes"
	if n := workCheckLines(out); n != 2 {
		t.Errorf("commits = %d, want 2", n)
	}
}

type cloudReleaseSpy struct{ releaseSpy }

func (*cloudReleaseSpy) Cloud() bool { return true }

// Closing the agy CLI does not end the remote turn, so every way of giving up a reached agy machine
// must leave the release file its agent waits for.
func TestAgyMachineIsToldToRelease(t *testing.T) {
	f := newFixture(t)
	marker := filepath.Join(filepath.Dir(filepath.Dir(f.remoteD)), ".sortie-release")
	f.s.Backend, f.s.Agent, f.s.Profile = "agy", "sortie-"+f.s.ID, "bench"
	released := func(step string) {
		t.Helper()
		if err := os.Remove(marker); err != nil {
			t.Errorf("%s left the VM waiting: %v", step, err)
		}
	}
	v, err := vm.Dial(t.Context(), connOf(f.s))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	gone := *f.s
	gone.ID = "1207-120001"
	if err := f.app.drain(t.Context(), v, &gone, true, false); err != nil {
		t.Fatal(err)
	}
	released("a retried drain")
	for _, profile := range []string{"bench", "shell"} {
		f.s.Profile = profile
		if err := f.app.rollback(&operationJournal{phase: opSetup}, f.s, &launch{backend: &cloudReleaseSpy{}}); err != nil {
			t.Fatal(err)
		}
		released(profile + " rollback")
	}
	if err := f.app.rollback(&operationJournal{phase: opSetup}, f.s, &launch{backend: &cloudReleaseSpy{}, unreached: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("rollback dialed a machine it never reached")
	}
}

// rm --force must try to reach an agy shell machine too, or its VM keeps a quota slot.
func TestForceRemoveAgyShellReachesMachine(t *testing.T) {
	f := newFixture(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	if err := f.app.Store.Save(&session.Session{
		ID: f.s.ID, Backend: "agy", Agent: "sortie-" + f.s.ID, Profile: "shell",
		Transport: session.TransportTailcat, Addr: "tc12345678901234567890", Created: f.s.Created,
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.run("rm", "--force", f.s.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.droppedEvidence(t); !strings.HasPrefix(got, "unreachable: ") {
		t.Errorf("evidence = %q, want the failed connection", got)
	}
}
