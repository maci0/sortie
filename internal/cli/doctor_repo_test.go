package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// doctorRepo changes to a clean, pushed GitHub repo and returns a function that prints doctor's checks.
func doctorRepo(t *testing.T) (dir string, doctor func(args ...string) string) {
	t.Helper()
	noGhStub(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir = t.TempDir()
	t.Chdir(dir)
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "base")
	git(t, dir, "remote", "add", "origin", "https://github.com/o/repo.git")
	git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	git(t, dir, "branch", "-q", "--set-upstream-to=origin/main")
	return dir, func(args ...string) string {
		var out bytes.Buffer
		a := &App{Out: &out, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
		_ = a.doctor(t.Context(), args)
		return out.String()
	}
}

// doctor refuses the repository names a launch refuses, on the same backends.
func TestDoctorRepositoryNamedLikeSessionFile(t *testing.T) {
	t.Setenv("SORTIE_EXPERIMENTAL_AGY", "1")
	dir, doctor := doctorRepo(t)
	for _, tt := range []struct {
		name string
		args []string
		fail bool
	}{
		{"env", []string{"--backend=agy"}, true},
		{"env", []string{"--backend=provider", "--provider=lab"}, true},
		{"env", []string{"--backend=grok"}, false},
		{"env", []string{"--backend=grok", "--profile=shell"}, false},
		{"environment", []string{"--backend=agy"}, false},
	} {
		git(t, dir, "remote", "set-url", "origin", "https://github.com/o/"+tt.name+".git")
		const row = "current dir is a clean, pushed GitHub repo"
		want := "ok    " + row + "\n"
		if tt.fail {
			want = "FAIL  " + row + ": cannot check out a repository named env on "
		}
		if out := doctor(tt.args...); !strings.Contains(out, want) {
			t.Errorf("%s %q: no %q in\n%s", tt.name, tt.args, want, out)
		}
	}
}

// doctor names an unset identity, also when git finds neither key and exits 1.
func TestDoctorNamesUnsetIdentity(t *testing.T) {
	t.Setenv("SORTIE_EXPERIMENTAL_AGY", "1")
	dir, doctor := doctorRepo(t)
	const (
		noName  = "FAIL  git user.name: git user.name is not set\n"
		noEmail = "FAIL  git user.email: git user.email is not set\n"
	)
	if out := doctor("--backend=agy"); !strings.Contains(out, noName) || !strings.Contains(out, noEmail) {
		t.Errorf("neither key set:\n%s", out)
	}
	git(t, dir, "config", "user.name", "t")
	if out := doctor("--backend=agy"); !strings.Contains(out, "ok    git user.name\n") || !strings.Contains(out, noEmail) {
		t.Errorf("only user.name set:\n%s", out)
	}
}
