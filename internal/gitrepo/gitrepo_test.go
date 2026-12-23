package gitrepo

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/textbound"
)

func TestParseGitHubRemoteInternal(t *testing.T) {
	t.Parallel()
	for url, want := range map[string]string{
		"git@github.com:maci0/zos.git":                           "maci0/zos",
		"git@github.com:maci0/zos":                               "maci0/zos",
		"https://github.com/maci0/zos.git":                       "maci0/zos",
		"https://github.com/maci0/zos/":                          "maci0/zos",
		"ssh://git@github.com/maci0/my.repo.git":                 "maci0/my.repo",
		"https://gitlab.com/maci0/zos.git":                       "",
		"/srv/git/zos.git":                                       "",
		"git@github.com:maci0/zos.git/extra":                     "",
		"https://github.com/maci0":                               "",
		"https://github.com/maci0/zos.git?x=1":                   "",
		"github.com/maci0/zos.git":                               "maci0/zos",
		"git@github.com:maci0/zos.git\nhttps://evil.example/x/y": "",
		// Other spellings git itself takes for the same repo.
		"https://GitHub.com/maci0/zos.git":                       "maci0/zos",
		"git@GitHub.com:maci0/zos.git":                           "maci0/zos",
		"https://maci0@github.com/maci0/zos.git":                 "maci0/zos",
		"https://x-access-token:s3cret@github.com/maci0/zos.git": "maci0/zos",
		"https://github.com:443/maci0/zos.git":                   "maci0/zos",
		"ssh://git@github.com:22/maci0/zos.git":                  "maci0/zos",
		"ssh://git@ssh.github.com:443/maci0/zos.git":             "maci0/zos",
		"org-123@github.com:maci0/zos.git":                       "maci0/zos",
		// The host is what follows the last @ before the path.
		"https://github.com@evil.example/maci0/zos.git":   "",
		"https://github.com:x@evil.example/maci0/zos.git": "",
		"https://evil.example/@github.com/maci0/zos.git":  "",
		"https://evil.example#@github.com/maci0/zos.git":  "",
		"https://evil.example?@github.com/maci0/zos.git":  "",
		"https://evil.example\\@github.com/maci0/zos.git": "",
		"https://github.com.evil.example/maci0/zos.git":   "",
		"https://notgithub.com/maci0/zos.git":             "",
		"evil.example:x@github.com:maci0/zos.git":         "",
	} {
		got, ok := ParseGitHubRemote(url)
		if got != want || ok != (want != "") {
			t.Errorf("ParseGitHubRemote(%q) = %q, %v; want %q", url, got, ok, want)
		}
	}
}

func TestGitPreservesEdgeSpaces(t *testing.T) {
	if testing.Short() {
		t.Skip("needs git")
	}
	// A repo dir with a leading space and a branch of an NBSP plus a name (legal per
	// check-ref-format: only ASCII space is banned) must survive GitCtx verbatim except
	// for git's trailing newline. TrimSpace would eat both.
	base := t.TempDir()
	dir := filepath.Join(base, " leading repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "config", "user.email", "t@e.c")
	gitIn(t, dir, "config", "user.name", "t")
	if err := os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "init")
	top, err := GitCtx(context.Background(), "-C", dir, "rev-parse", "--show-toplevel")
	if err != nil {
		t.Fatal(err)
	}
	// EvalSymlinks: /tmp may be a symlink on some systems; compare cleaned forms.
	wantTop, _ := filepath.EvalSymlinks(dir)
	if top != wantTop && top != dir {
		t.Errorf("Top preserved = %q, want %q", top, wantTop)
	}
	branch := "\u00a0lead"
	c := exec.Command("git", "-C", dir, "checkout", "-q", "-b", branch)
	if out, err := c.CombinedOutput(); err != nil {
		t.Skipf("branch %q not creatable here: %v\n%s", branch, err, out)
	}
	got, err := GitCtx(context.Background(), "-C", dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if got != branch {
		t.Errorf("branch = %q, want %q (NBSP must not be trimmed)", got, branch)
	}
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "protocol.version=0", "-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -oBatchMode=yes -oConnectTimeout=2 -oStrictHostKeyChecking=no")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func inRepo(t *testing.T, dir string) {
	t.Helper()
	prev, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(prev) })
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	t.Setenv("GIT_SSH_COMMAND", "ssh -oBatchMode=yes -oConnectTimeout=2 -oStrictHostKeyChecking=no")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "init.defaultBranch")
	t.Setenv("GIT_CONFIG_VALUE_0", "main")
}

func newRepo(t *testing.T, originURL, branchSetup string) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	if err := os.WriteFile(os.Getenv("GIT_CONFIG_GLOBAL"), []byte("[init]\n\tdefaultBranch = main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	origin := filepath.Join(work, "origin.git")
	gitRun(t, work, "init", "-q", "--bare", "-b", "main", origin)
	local := filepath.Join(work, "local")
	gitRun(t, work, "clone", "-q", origin, local)
	gitRun(t, local, "checkout", "-q", "-b", "main")
	gitRun(t, local, "commit", "-q", "--allow-empty", "-m", "base")
	gitRun(t, local, "push", "-q", "-u", "origin", "main")
	if originURL != "" {
		gitRun(t, local, "remote", "set-url", "origin", originURL)
	}
	switch branchSetup {
	case "clean":
	case "dirty":
		if err := os.WriteFile(filepath.Join(local, "dirty.txt"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	case "unpushed":
		gitRun(t, local, "commit", "-q", "--allow-empty", "-m", "ahead")
	case "no-upstream":
		gitRun(t, local, "checkout", "-q", "-b", "feature")
	default:
		t.Fatalf("unknown setup %q", branchSetup)
	}
	return local
}

func TestCheck(t *testing.T) {
	t.Run("clean pushed github repo", func(t *testing.T) {
		local := newRepo(t, "git@github.com:maci0/zos.git", "clean")
		inRepo(t, local)
		info, err := CheckCtx(context.Background())
		if err != nil {
			t.Fatalf("Check = %v", err)
		}
		// git reports the resolved path; macOS temp dirs sit behind /var -> /private/var.
		wantTop, err := filepath.EvalSymlinks(local)
		if err != nil {
			t.Fatal(err)
		}
		if info.Repo != "maci0/zos" || info.Branch != "main" || info.Top != wantTop {
			t.Errorf("Check info = %+v, want main maci0/zos %s", info, wantTop)
		}
	})
	t.Run("dirty tree refused", func(t *testing.T) {
		local := newRepo(t, "git@github.com:maci0/zos.git", "dirty")
		inRepo(t, local)
		if _, err := CheckCtx(context.Background()); err == nil || !strings.Contains(err.Error(), "uncommitted") {
			t.Errorf("dirty Check err = %v, want uncommitted refusal", err)
		}
	})
	// A listing with many path entries is read up to the first one: the dirty
	// refusal still wins over the unpushed count parsed from the headers above
	// it, and that count survives for the check that follows.
	t.Run("long dirty listing keeps branch state", func(t *testing.T) {
		local := newRepo(t, "git@github.com:maci0/zos.git", "unpushed")
		inRepo(t, local)
		dir := filepath.Join(local, "many")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := range 300 {
			if err := os.WriteFile(filepath.Join(dir, "f"+strconv.Itoa(i)), []byte("v1"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		gitRun(t, local, "add", "-A")
		gitRun(t, local, "commit", "-qm", "many")
		for i := range 300 {
			if err := os.WriteFile(filepath.Join(dir, "f"+strconv.Itoa(i)), []byte("v2"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if out := gitRun(t, local, "status", "--porcelain=v2", "--branch"); strings.Count(out, "\n1 ") != 300 {
			t.Fatalf("status lists %d modified entries, want 300", strings.Count(out, "\n1 "))
		}
		if _, err := CheckCtx(context.Background()); err == nil || !strings.Contains(err.Error(), "uncommitted") {
			t.Errorf("dirty Check err = %v, want uncommitted refusal", err)
		}
		gitRun(t, local, "restore", ".")
		if _, err := CheckCtx(context.Background()); err == nil || !strings.Contains(err.Error(), "unpushed") {
			t.Errorf("clean Check err = %v, want unpushed refusal", err)
		}
	})
	t.Run("unpushed commits refused", func(t *testing.T) {
		local := newRepo(t, "git@github.com:maci0/zos.git", "unpushed")
		inRepo(t, local)
		if _, err := CheckCtx(context.Background()); err == nil || !strings.Contains(err.Error(), "unpushed") {
			t.Errorf("unpushed Check err = %v, want unpushed refusal", err)
		}
	})
	t.Run("no upstream refused", func(t *testing.T) {
		local := newRepo(t, "git@github.com:maci0/zos.git", "no-upstream")
		inRepo(t, local)
		if _, err := CheckCtx(context.Background()); err == nil || !strings.Contains(err.Error(), "no upstream") {
			t.Errorf("no-upstream Check err = %v, want no-upstream refusal", err)
		}
	})
	t.Run("non-github origin refused", func(t *testing.T) {
		local := newRepo(t, "https://gitlab.com/maci0/zos.git", "clean")
		inRepo(t, local)
		if _, err := CheckCtx(context.Background()); err == nil || !strings.Contains(err.Error(), "not a GitHub") {
			t.Errorf("gitlab Check err = %v, want not-a-GitHub refusal", err)
		}
	})
	t.Run("outside a repo refused", func(t *testing.T) {
		base := t.TempDir()
		outside := filepath.Join(base, "sub")
		if err := os.MkdirAll(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		// TMPDIR may sit inside this repo (make test puts it under .scratch/), so a ceiling
		// at base stops git walking up to the checkout running `go test`, and GIT_DIR and
		// GIT_WORK_TREE point at nonexistent paths so discovery fails regardless of TMPDIR.
		ceiling := base
		if prev := os.Getenv("GIT_CEILING_DIRECTORIES"); prev != "" {
			ceiling = prev + string(os.PathListSeparator) + ceiling
		}
		t.Setenv("GIT_CEILING_DIRECTORIES", ceiling)
		t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "nope", ".git"))
		t.Setenv("GIT_WORK_TREE", filepath.Join(t.TempDir(), "nope"))
		inRepo(t, outside)
		if _, err := CheckCtx(context.Background()); err == nil || !strings.Contains(err.Error(), "not in a git repo") {
			t.Errorf("outside Check err = %v, want not-in-a-repo refusal", err)
		}
	})
	t.Run("detached HEAD refused", func(t *testing.T) {
		local := newRepo(t, "git@github.com:maci0/zos.git", "clean")
		head := gitRun(t, local, "rev-parse", "HEAD")
		gitRun(t, local, "checkout", "-q", head)
		inRepo(t, local)
		if _, err := CheckCtx(context.Background()); err == nil || !strings.Contains(err.Error(), "detached") {
			t.Errorf("detached Check err = %v, want detached refusal", err)
		}
	})
	t.Run("no origin refused", func(t *testing.T) {
		// The upstream check runs before origin, so pin both a repo with neither and one
		// whose upstream resolves but has no origin remote.
		local := newRepo(t, "git@github.com:maci0/zos.git", "clean")
		gitRun(t, local, "remote", "remove", "origin")
		inRepo(t, local)
		if _, err := CheckCtx(context.Background()); err == nil {
			t.Error("no-origin Check succeeded")
		}
		closeToOriginLocal := newRepo(t, "git@github.com:maci0/zos.git", "clean")
		gitRun(t, closeToOriginLocal, "remote", "remove", "origin")
		gitRun(t, closeToOriginLocal, "remote", "add", "upstream", filepath.Join(filepath.Dir(closeToOriginLocal), "origin.git"))
		gitRun(t, closeToOriginLocal, "fetch", "-q", "upstream", "main")
		gitRun(t, closeToOriginLocal, "branch", "--set-upstream-to=upstream/main", "main")
		inRepo(t, closeToOriginLocal)
		if _, err := CheckCtx(context.Background()); err == nil || !strings.Contains(err.Error(), "no origin") {
			t.Errorf("upstream-but-no-origin Check err = %v, want no-origin refusal", err)
		}
	})
}

// The machine clones origin, so pushing to another remote is not enough.
func TestCheckUpstreamOnOtherRemote(t *testing.T) {
	local := newRepo(t, "git@github.com:maci0/zos.git", "clean")
	bare := filepath.Join(filepath.Dir(local), "origin.git")
	gitRun(t, local, "remote", "add", "fork", bare)
	gitRun(t, local, "push", "-q", "-u", "fork", "main")
	inRepo(t, local)
	if _, err := CheckCtx(t.Context()); err != nil {
		t.Errorf("same commit on both remotes: %v", err)
	}
	gitRun(t, local, "commit", "-q", "--allow-empty", "-m", "fork only")
	gitRun(t, local, "push", "-q", "fork", "main")
	if _, err := CheckCtx(t.Context()); err == nil || !strings.Contains(err.Error(), "origin lacks") {
		t.Errorf("commit missing on origin: %v", err)
	}
	gitRun(t, local, "checkout", "-q", "-b", "topic")
	gitRun(t, local, "push", "-q", "-u", "fork", "topic")
	if _, err := CheckCtx(t.Context()); err == nil || !strings.Contains(err.Error(), "not known on origin") {
		t.Errorf("branch missing on origin: %v", err)
	}
}

// A branch started from origin/main tracks it, so its commits stay ahead of the upstream after a
// push to a branch of its own name. The machine clones that branch: only it decides.
func TestCheckBranchTrackingMain(t *testing.T) {
	local := newRepo(t, "", "clean")
	gitRun(t, local, "checkout", "-q", "-b", "feature", "--track", "origin/main")
	gitRun(t, local, "commit", "-q", "--allow-empty", "-m", "work")
	gitRun(t, local, "push", "-q", "origin", "feature")
	gitRun(t, local, "remote", "set-url", "origin", "git@github.com:maci0/zos.git")
	inRepo(t, local)
	if info, err := CheckCtx(t.Context()); err != nil || info.Branch != "feature" {
		t.Errorf("pushed branch: %+v, %v", info, err)
	}
	gitRun(t, local, "commit", "-q", "--allow-empty", "-m", "local only")
	if _, err := CheckCtx(t.Context()); err == nil || !strings.Contains(err.Error(), "origin lacks") {
		t.Errorf("commit missing on origin: %v", err)
	}
}

// CheckCtx reads branch state from one porcelain v2 status; a user's
// status.aheadBehind=false must not hide an unpushed branch.
func TestCheckAheadBehindConfig(t *testing.T) {
	local := newRepo(t, "git@github.com:maci0/zos.git", "unpushed")
	inRepo(t, local)
	gitRun(t, local, "config", "status.aheadBehind", "false")
	if _, err := CheckCtx(context.Background()); err == nil || !strings.Contains(err.Error(), "unpushed") {
		t.Errorf("unpushed Check err = %v, want unpushed refusal", err)
	}
}

// A branch whose upstream was deleted from the remote keeps branch.upstream
// but loses branch.ab, and the VM's clone of it would fail; CheckCtx refuses
// it, as rev-parse @{u} did before status carried the state.
func TestCheckGoneUpstreamRefused(t *testing.T) {
	local := newRepo(t, "git@github.com:maci0/zos.git", "clean")
	bare := filepath.Join(filepath.Dir(local), "origin.git")
	gitRun(t, local, "checkout", "-q", "-b", "gone")
	gitRun(t, local, "remote", "add", "work", bare)
	gitRun(t, local, "push", "-q", "-u", "work", "gone")
	gitRun(t, local, "push", "-q", "work", "--delete", "gone")
	gitRun(t, local, "fetch", "-q", "--prune", "work")
	inRepo(t, local)
	if out := gitRun(t, local, "status", "--porcelain=v2", "--branch"); strings.Contains(out, "# branch.ab") {
		t.Fatalf("status still reports branch.ab for a gone upstream: %q", out)
	}
	if _, err := CheckCtx(context.Background()); err == nil || !strings.Contains(err.Error(), "no upstream") {
		t.Errorf("gone-upstream Check err = %v, want no-upstream refusal", err)
	}
}

// GitCtx errors name only the git subcommand, never the "-C <repo>" argv
// (the repo path names the user), and the stderr snippet has $HOME collapsed.
func TestGitCtxErrorOmitsRepoPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	repo := filepath.Join(home, "janeq-private-repo")
	// A nonexistent -C dir makes git fail deterministically ("cannot
	// change to ..."); otherwise a stray global config could make git
	// succeed and the leak check pass without seeing an error.
	if _, err := GitCtx(context.Background(), "-C", repo, "config", "user.email"); err == nil {
		t.Fatalf("git -C %s config succeeded, want failure on the missing dir", repo)
	} else {
		if strings.Contains(err.Error(), home) || strings.Contains(err.Error(), repo) {
			t.Errorf("git error echoes repo path: %v", err)
		}
		if !strings.Contains(err.Error(), "git config") {
			t.Errorf("git error lost subcommand label: %v", err)
		}
	}
}

func TestGitSubcommandLabel(t *testing.T) {
	cases := map[string][]string{
		"status":    {"status", "--porcelain"},
		"rev-parse": {"-C", "/home/janeq/r", "rev-parse", "HEAD"},
		"config":    {"-c", "core.pager=cat", "-C", "/home/janeq/r", "config", "user.email"},
		"":          {"-C", "/home/janeq/r"},
	}
	for want, args := range cases {
		if got := textbound.SingleLine(gitSubcommand(args)); got != want {
			t.Errorf("gitSubcommand(%v) = %q, want %q", args, got, want)
		}
	}
}

// A session records the repo of the URL git uses for origin, so finding a restored session by its
// checkout must read the same one: the first of several, with insteadOf applied.
func TestRepoOfDirReadsOriginAsCheck(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	if err := os.WriteFile(os.Getenv("GIT_CONFIG_GLOBAL"), []byte("[url \"git@github.com:\"]\n\tinsteadOf = gh:\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	gitRun(t, dir, "init", "-q")
	if got := RepoOfDir(dir); got != "" {
		t.Errorf("no origin: RepoOfDir = %q, want none", got)
	}
	gitRun(t, dir, "remote", "add", "origin", "gh:maci0/zos")
	if got := RepoOfDir(dir); got != "maci0/zos" {
		t.Errorf("insteadOf: RepoOfDir = %q, want maci0/zos", got)
	}
	gitRun(t, dir, "remote", "set-url", "--add", "origin", "https://gitlab.com/maci0/mirror.git")
	if got := RepoOfDir(dir); got != "maci0/zos" {
		t.Errorf("second URL: RepoOfDir = %q, want maci0/zos", got)
	}
}
