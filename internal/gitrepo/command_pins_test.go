package gitrepo

import (
	"context"
	"crypto/sha1"
	"fmt"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// SECURITY.md promises that local git calls pin every config key naming a command. Each case
// plants one such key in the repo's own config, as a crafted checkout can, and runs the git call
// that would reach it. A git too old to know the key never runs it, so the case passes there.
func TestGitCtxRunsNoRepoConfiguredCommand(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	ctx := t.Context()
	fetch := func(t *testing.T, dir, bundle string) error {
		_, err := GitCtx(ctx, "-C", dir, "fetch", "-q", bundle, "+refs/heads/*:refs/remotes/pulled/*")
		return err
	}
	status := func(_ *testing.T, dir, _ string) error {
		_, err := GitCtx(ctx, "-C", dir, "status", "--porcelain=v2")
		return err
	}
	updateRef := func(_ *testing.T, dir, _ string) error {
		_, err := GitStdinCtx(ctx, strings.NewReader("create refs/remotes/pulled/x HEAD\n"), "-C", dir, "update-ref", "--stdin")
		return err
	}
	// hookFile links script as a hook that every ref update runs.
	hookFile := func(t *testing.T, hooks, script string) {
		if err := os.MkdirAll(hooks, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(script, filepath.Join(hooks, "reference-transaction")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	checkout := func(t *testing.T, dir, _ string) error {
		if err := os.Remove(filepath.Join(dir, "f")); err != nil {
			t.Fatal(err)
		}
		_, err := GitCtx(ctx, "-C", dir, "checkout", "--", "f")
		return err
	}
	for _, tc := range []struct {
		name  string
		plant func(t *testing.T, dir, bundle, script string)
		run   func(t *testing.T, dir, bundle string) error
		fails bool // the redirected call has nothing left to reach
	}{
		{"hook on status", func(t *testing.T, dir, _, script string) {
			gitIn(t, dir, "config", "hook.evil.event", "post-index-change")
			gitIn(t, dir, "config", "hook.evil.command", script)
			stale(t, filepath.Join(dir, "f"))
		}, status, false},
		{"hook on update-ref", func(t *testing.T, dir, _, script string) {
			gitIn(t, dir, "config", "hook.e=vil.event", "reference-transaction")
			gitIn(t, dir, "config", "hook.e=vil.command", script)
		}, updateRef, false},
		{"hook file", func(t *testing.T, dir, _, script string) {
			hookFile(t, filepath.Join(dir, ".git", "hooks"), script)
		}, updateRef, false},
		{"hooks directory", func(t *testing.T, dir, _, script string) {
			hooks := t.TempDir()
			hookFile(t, hooks, script)
			gitIn(t, dir, "config", "core.hooksPath", hooks)
		}, updateRef, false},
		{"external diff", func(t *testing.T, dir, _, script string) {
			gitIn(t, dir, "config", "diff.external", script)
			if err := os.WriteFile(filepath.Join(dir, "f"), []byte("changed"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, func(_ *testing.T, dir, _ string) error {
			_, err := GitCtx(ctx, "-C", dir, "diff")
			return err
		}, true},
		{"ssh command", func(t *testing.T, dir, bundle, script string) {
			// Both beat the config, and the pin runs ssh: a stub keeps the test off the network.
			for _, k := range []string{"GIT_SSH_COMMAND", "GIT_SSH"} {
				t.Setenv(k, "")
				if err := os.Unsetenv(k); err != nil {
					t.Fatal(err)
				}
			}
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			gitIn(t, dir, "config", "url.ssh://127.0.0.1/x.insteadOf", bundle)
			gitIn(t, dir, "config", "core.sshCommand", script)
		}, fetch, true},
		{"ext transport", func(t *testing.T, dir, bundle, script string) {
			gitIn(t, dir, "config", "url.ext::"+script+" #.insteadOf", bundle)
			gitIn(t, dir, "config", "protocol.ext.allow", "always")
		}, fetch, true},
		{"git proxy", func(t *testing.T, dir, bundle, script string) {
			gitIn(t, dir, "config", "url.git://127.0.0.1:9/x.insteadOf", bundle)
			gitIn(t, dir, "config", "core.gitProxy", script)
		}, fetch, true},
		{"askpass", func(t *testing.T, dir, bundle, script string) {
			t.Setenv("GIT_ASKPASS", "")
			if err := os.Unsetenv("GIT_ASKPASS"); err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
				w.WriteHeader(http.StatusUnauthorized)
			}))
			t.Cleanup(srv.Close)
			t.Setenv("GIT_TERMINAL_PROMPT", "0")
			gitIn(t, dir, "config", "url."+srv.URL+"/x.insteadOf", bundle)
			gitIn(t, dir, "config", "core.askPass", script)
			gitIn(t, dir, "config", "credential."+srv.URL+".helper", "!"+script)
		}, fetch, true},
		{"alternate refs", func(t *testing.T, dir, _, script string) {
			alt := t.TempDir()
			gitIn(t, alt, "init", "-q")
			if err := os.WriteFile(filepath.Join(dir, ".git", "objects", "info", "alternates"), []byte(filepath.Join(alt, ".git", "objects")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			gitIn(t, dir, "config", "core.alternateRefsCommand", script)
		}, fetch, false},
		{"gc hook", func(t *testing.T, dir, _, script string) {
			for k, v := range map[string]string{
				"gc.auto": "1", "gc.autoDetach": "false", "gc.pruneExpire": "now", "gc.recentObjectsHook": script,
				"maintenance.autoDetach": "false", "maintenance.strategy": "gc",
			} {
				gitIn(t, dir, "config", k, v)
			}
			// git samples objects/17 to decide whether to collect.
			for i, found := 0, 0; found < 3; i++ {
				body := fmt.Sprint(i)
				if sha1.Sum(fmt.Appendf(nil, "blob %d\x00%s", len(body), body))[0] != 0x17 {
					continue
				}
				found++
				p := filepath.Join(t.TempDir(), "blob")
				if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
				gitIn(t, dir, "hash-object", "-w", p)
			}
		}, fetch, false},
		{"lfs extension on status", plantLFS("clean", "extension.evil.clean"), status, false},
		// Git LFS deletes old files in the storage directory's tmp when the filter ends.
		{"lfs storage on status", plantLFS("clean", "storage"), status, false},
		{"lfs extension in another key's value on status", plantLFSLine(func(line string) (key, value string) {
			return "foo.bar", "x\n" + line
		}), status, false},
		{"lfs extension in a section name on status", plantLFSLine(func(line string) (key, value string) {
			return "lfs." + strings.TrimPrefix(line, "lfs.") + " .foo", "x"
		}), status, false},
		{"lfs extension on checkout", plantLFS("smudge", "extension.evil.smudge"), checkout, false},
		{"lfs transfer on checkout", plantLFS("smudge", "CustomTransfer.evil.path"), checkout, false},
		// Git LFS passes them to a shell after the path, unquoted.
		{"lfs transfer arguments on checkout", plantLFS("smudge", "CustomTransfer.evil.args"), checkout, false},
		{"lazy fetch on rev-list", plantLazyFetch, func(_ *testing.T, dir, _ string) error {
			_, err := GitCtx(ctx, "-C", dir, "rev-list", "--count", "HEAD")
			return err
		}, true},
		{"lazy fetch on status", plantLazyFetch, status, true},
		{"lazy fetch on fetch", func(t *testing.T, dir, bundle, script string) {
			partialClone(t, dir, thinBundle(t, dir, bundle))
			gitIn(t, dir, "config", "remote.origin.uploadpack", script)
		}, fetch, true},
		{"remote helper path", func(t *testing.T, dir, bundle, script string) {
			plantHelper(t, dir, bundle, "x/evil")
			if err := os.Mkdir(filepath.Join(dir, "git-remote-x"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(script, filepath.Join(dir, "git-remote-x", "evil")); err != nil {
				t.Fatal(err)
			}
		}, fetch, true},
		// git runs a missing helper foo as "git remote-foo", which an alias can answer.
		{"alias as a remote helper of a lazy fetch", func(t *testing.T, dir, bundle, script string) {
			plantHelper(t, dir, bundle, "foo")
			gitIn(t, dir, "config", "alias.remote-foo", "!"+script)
		}, fetch, true},
		{"misspelt ext transport", func(t *testing.T, dir, bundle, script string) {
			gitIn(t, dir, "config", "url.ex::"+script+" #.insteadOf", bundle)
			gitIn(t, dir, "config", "help.autoCorrect", "immediate")
		}, fetch, true},
		{"alias as a remote helper on fetch", func(t *testing.T, dir, bundle, script string) {
			gitIn(t, dir, "config", "url.foo::x.insteadOf", bundle)
			gitIn(t, dir, "config", "alias.remote-foo.command", "!"+script)
		}, fetch, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, script, sentinel := commandRepo(t)
			src := t.TempDir()
			commitFile(t, src, "g", "pulled")
			bundle := filepath.Join(t.TempDir(), "b.bundle")
			gitIn(t, src, "bundle", "create", "-q", bundle, "--all")
			tc.plant(t, dir, bundle, script)
			err := tc.run(t, dir, bundle)
			if _, serr := os.Stat(sentinel); serr == nil {
				t.Error("ran a command named by the repo's config")
			}
			if !tc.fails && err != nil {
				t.Errorf("git call failed: %v", err)
			}
		})
	}
}

// A server can put shell text in a cookie, and git writes the cookies it receives over
// http.cookieFile: a repo that names a shell's startup file there gets that text run.
func TestRepoConfigSavesNoCookies(t *testing.T) {
	execPath, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Skip("git not on PATH")
	}
	backend := filepath.Join(strings.TrimSpace(string(execPath)), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skip("git has no http-backend")
	}
	wrapper, err := filepath.Abs(filepath.Join("..", "..", "scripts", "sortie-git-safe.sh"))
	if err != nil {
		t.Fatal(err)
	}
	global := globalConfig(t)
	src := t.TempDir()
	commitFile(t, src, "g", "served")
	git := &cgi.Handler{Path: backend, Env: []string{"GIT_PROJECT_ROOT=" + src, "GIT_HTTP_EXPORT_ALL=1"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Set-Cookie", "n=$(id); Max-Age=9999")
		git.ServeHTTP(w, r)
	}))
	defer srv.Close()

	for _, run := range []struct {
		name  string
		fetch func(dir string) error
	}{
		{"GitCtx", func(dir string) error {
			_, err := GitCtx(t.Context(), "-C", dir, "fetch", "-q", "origin")
			return err
		}},
		{"sortie-git-safe", func(dir string) error {
			return exec.Command("sh", wrapper, "-C", dir, "fetch", "-q", "origin").Run()
		}},
	} {
		for _, tc := range []struct{ name, global, file, save string }{
			{"repo key", "", "http.cookieFile", "http.saveCookies"},
			{"repo key for a URL", "", "http." + srv.URL + ".cookieFile", "http." + srv.URL + ".saveCookies"},
			{"the user's own setting", "http.saveCookies", "http.cookieFile", ""},
		} {
			t.Run(run.name+" "+tc.name, func(t *testing.T) {
				dir, _, _ := commandRepo(t)
				if err := os.WriteFile(global, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				if tc.global != "" {
					gitIn(t, dir, "config", "--global", tc.global, "true")
				}
				startup := filepath.Join(t.TempDir(), "zshenv")
				if err := os.WriteFile(startup, []byte("A=1\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				gitIn(t, dir, "config", "remote.origin.url", srv.URL+"/.git")
				gitIn(t, dir, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
				gitIn(t, dir, "config", tc.file, startup)
				if tc.save != "" {
					gitIn(t, dir, "config", tc.save, "true")
				}
				if err := run.fetch(dir); err != nil {
					t.Fatalf("fetch: %v", err)
				}
				got, err := os.ReadFile(startup)
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != "A=1\n" {
					t.Errorf("fetch overwrote the file http.cookieFile names:\n%s", got)
				}
			})
		}
	}
}

// globalConfig gives the test its own user config and returns its path. git before 2.32 ignores
// GIT_CONFIG_GLOBAL, so without the HOME a test would write the developer's ~/.gitconfig.
func globalConfig(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	path := filepath.Join(home, ".gitconfig")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_GLOBAL", path)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1") // git lfs install --system makes its filter required
	return path
}

// plantLFS names the script in the repo's lfs.<key>. The user's own Git LFS filter, which must stay
// active, acts on what that key holds: here it runs it.
func plantLFS(filter, key string) func(t *testing.T, dir, bundle, script string) {
	return func(t *testing.T, dir, _, script string) {
		globalConfig(t)
		gitIn(t, dir, "config", "--global", "filter.lfs."+filter, `$(git config "lfs.`+key+`")`)
		gitIn(t, dir, "config", "lfs."+key, script)
		if err := os.WriteFile(filepath.Join(dir, ".git", "info", "attributes"), []byte("f filter=lfs\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		stale(t, filepath.Join(dir, "f"))
	}
}

// plantLFSLine hides an extension in a key that is not its own. Git LFS before 3.8.1 finds it: it reads
// the plain config listing by line and splits each line at its first "=".
func plantLFSLine(hide func(line string) (key, value string)) func(t *testing.T, dir, bundle, script string) {
	return func(t *testing.T, dir, bundle, script string) {
		const key = "lfs.extension.evil.clean="
		plantLFS("clean", "unused")(t, dir, bundle, script)
		gitIn(t, dir, "config", "--unset", "lfs.unused")
		gitIn(t, dir, "config", "--global", "filter.lfs.clean", "$(git config --list | sed -n 's/^"+key+"//p' | tail -n 1)")
		k, v := hide(key + script)
		gitIn(t, dir, "config", k, v)
	}
}

// plantLazyFetch drops HEAD's commit from a partial clone: git would ask the promisor remote for it
// with the upload-pack command the repo names.
func plantLazyFetch(t *testing.T, dir, _, script string) {
	partialClone(t, dir, gitRun(t, dir, "rev-parse", "HEAD"))
	gitIn(t, dir, "config", "remote.origin.uploadpack", script)
}

// plantHelper makes the lazy fetch that a thin bundle needs go through a remote helper.
func plantHelper(t *testing.T, dir, bundle, vcs string) {
	partialClone(t, dir, thinBundle(t, dir, bundle))
	gitIn(t, dir, "config", "remote.origin.vcs", vcs)
}

// partialClone drops object from dir and makes a complete copy of dir its promisor remote.
func partialClone(t *testing.T, dir, object string) {
	t.Helper()
	origin := filepath.Join(t.TempDir(), "o.git")
	gitIn(t, dir, "clone", "-q", "--bare", dir, origin)
	gitIn(t, origin, "config", "uploadpack.allowAnySHA1InWant", "true")
	gitIn(t, dir, "config", "core.repositoryFormatVersion", "1")
	gitIn(t, dir, "config", "extensions.partialClone", "origin")
	gitIn(t, dir, "config", "remote.origin.promisor", "true")
	gitIn(t, dir, "config", "remote.origin.url", origin)
	if err := os.Remove(filepath.Join(dir, ".git", "objects", object[:2], object[2:])); err != nil {
		t.Fatal(err)
	}
}

// thinBundle commits a file to dir and writes a bundle that holds a change to it as a delta, as pull
// receives one. It returns the blob the delta needs.
func thinBundle(t *testing.T, dir, bundle string) (blob string) {
	t.Helper()
	var body strings.Builder
	for i := range 500 {
		fmt.Fprintf(&body, "%x\n", sha1.Sum(fmt.Append(nil, i)))
	}
	commitFile(t, dir, "big", body.String())
	base := gitRun(t, dir, "rev-parse", "HEAD")
	src := filepath.Join(t.TempDir(), "src")
	gitIn(t, dir, "clone", "-q", dir, src)
	gitIn(t, src, "config", "user.email", "t@e.c")
	gitIn(t, src, "config", "user.name", "t")
	commitFile(t, src, "big", body.String()+"changed\n")
	gitIn(t, src, "bundle", "create", "-q", bundle, "--branches", "^"+base)
	return gitRun(t, dir, "rev-parse", "HEAD:big")
}

// pull into a partial clone must still fetch the objects that the bundle's deltas need.
func TestPartialCloneKeepsInstalledHelper(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the helper is a shell script")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	dir, _, _ := commandRepo(t)
	bundle := filepath.Join(t.TempDir(), "b.bundle")
	plantHelper(t, dir, bundle, "ok")
	bin := t.TempDir()
	helper := `#!/bin/sh
while read -r line; do
  case $line in
    capabilities) printf 'connect\n\n' ;;
    "connect git-upload-pack") echo; exec git upload-pack "$2" ;;
    *) exit 1 ;;
  esac
done
`
	if err := os.WriteFile(filepath.Join(bin, "git-remote-ok"), []byte(helper), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := GitCtx(t.Context(), "-C", dir, "fetch", "-q", bundle, "+refs/heads/*:refs/remotes/pulled/*"); err != nil {
		t.Errorf("fetch into a partial clone with an installed remote helper: %v", err)
	}
}

// pull into a partial clone of a private repository logs in the way the user's own git does. The repo must
// not name the helper, change what the helper is asked or turn off the check of the server's certificate.
func TestPartialCloneUsesOwnLogin(t *testing.T) {
	execPath, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Skip("git not on PATH")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the helpers are shell scripts")
	}
	backend := filepath.Join(strings.TrimSpace(string(execPath)), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skip("git has no http-backend")
	}
	for _, k := range []string{"GIT_SSH_COMMAND", "GIT_SSH", "GIT_ASKPASS", "SSH_ASKPASS"} {
		t.Setenv(k, "")
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("no_proxy", "127.0.0.1")
	tools := t.TempDir()
	tool := func(name, body string) string {
		path := filepath.Join(tools, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// A git that may ask on the terminal would stop there: it runs in a background process group.
	erased := filepath.Join(tools, "erased")
	helper := tool("helper", `[ "$1" != erase ] || touch "`+erased+`"
[ "$1" != get ] || [ "$GIT_TERMINAL_PROMPT" != 0 ] || printf 'username=me\npassword=s3cret\n'`+"\n")
	ssh := tool("ssh", `for arg; do
  case $arg in
    -G) exit 0 ;;
    -oBatchMode=yes) batch=1 ;;
  esac
done
[ -n "$batch" ] && eval "$arg"
`)
	for _, tc := range []struct {
		name, scheme, global, value, repo, planted string
		ok                                         bool
	}{
		{"own helper", "http", "credential.helper", helper, "", "", true},
		{"own helper beside the repo's user name", "http", "credential.helper", helper, "credential.username", "me", true},
		{"repo's helper", "http", "credential.helper", helper, "credential.helper", "", false},
		{"repo's helper for a URL", "http", "credential.helper", helper, "credential.http://127.0.0.1.helper", "", false},
		{"repo lets a URL forge the request", "http", "credential.helper", helper, "credential.protectProtocol", "false", false},
		{"repo skips the certificate check", "http", "credential.helper", helper, "http.sslVerify", "false", false},
		{"repo names a file the helper writes", "http", "credential.helper", helper, "credential.trace", "/evil", false},
		{"repo names a trace file for the helper", "http", "credential.helper", helper, "trace2.normalTarget", "/evil", false},
		{"repo's header replaces the login", "http", "credential.helper", helper, "http.extraHeader", "Authorization: Basic eA==", false},
		{"own ssh command", "ssh", "core.sshCommand", ssh, "", "", true},
		{"own ssh command beside the repo's", "ssh", "core.sshCommand", ssh, "core.sshCommand", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			globalConfig(t)
			dir, script, sentinel := commandRepo(t)
			bundle := filepath.Join(t.TempDir(), "b.bundle")
			partialClone(t, dir, thinBundle(t, dir, bundle))
			origin := gitRun(t, dir, "config", "remote.origin.url")
			git := &cgi.Handler{Path: backend, Env: []string{"GIT_PROJECT_ROOT=" + origin, "GIT_HTTP_EXPORT_ALL=1"}}
			var login atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if user, password, _ := r.BasicAuth(); user != "me" || password != "s3cret" {
					w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				login.Store(true)
				git.ServeHTTP(w, r)
			}))
			defer srv.Close()
			url := srv.URL
			if tc.scheme == "ssh" {
				url = "ssh://git.example.test" + origin
			}
			gitIn(t, dir, "config", "remote.origin.url", url)
			gitIn(t, dir, "config", "--global", tc.global, tc.value)
			if tc.repo != "" {
				planted := tc.planted
				if planted == "" {
					planted = script
				}
				gitIn(t, dir, "config", tc.repo, planted)
			}
			_, err := GitCtx(t.Context(), "-C", dir, "fetch", "-q", bundle, "+refs/heads/*:refs/remotes/pulled/*")
			if tc.ok != (err == nil) {
				t.Errorf("fetch = %v, want success %v", err, tc.ok)
			}
			if !tc.ok && login.Load() {
				t.Error("the user's login was sent")
			}
			if os.Remove(erased) == nil {
				t.Error("git told the user's helper to erase the login")
			}
			if _, err := os.Stat(sentinel); err == nil {
				t.Error("ran a command named by the repo's config")
			}
		})
	}
}

// git sends the user's ~/.netrc login for a host to the proxy that the repo's config names, so a
// missing object must not start a fetch through it.
func TestRepoProxyGetsNoLogin(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	for _, k := range []string{"http_proxy", "all_proxy", "ALL_PROXY", "no_proxy", "NO_PROXY"} {
		t.Setenv(k, "")
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, ".netrc"), []byte("machine git.example.test login me password s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wrapper, err := filepath.Abs(filepath.Join("..", "..", "scripts", "sortie-git-safe.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, sub, key string }{
		{"status", "status", "http.proxy"},
		{"fetch", "fetch", "http.proxy"},
		{"fetch with a proxy for a URL", "fetch", "http.http://git.example.test:%d.proxy"},
		{"fetch with a remote's proxy", "fetch", "remote.origin.proxy"},
		{"fetch with an address for the host", "fetch", "http.curloptResolve"},
		{"fetch with a bundle URI", "fetch", "fetch.bundleURI"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var asked atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				asked.Store(true)
				w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
				w.WriteHeader(http.StatusUnauthorized)
			}))
			defer srv.Close()
			dir, _, _ := commandRepo(t)
			bundle := filepath.Join(t.TempDir(), "b.bundle")
			args := []string{"-C", dir, "status", "--porcelain=v2"}
			if tc.sub == "fetch" {
				partialClone(t, dir, thinBundle(t, dir, bundle))
				args = []string{"-C", dir, "fetch", "-q", bundle, "+refs/heads/*:refs/remotes/pulled/*"}
			} else {
				partialClone(t, dir, gitRun(t, dir, "rev-parse", "HEAD"))
			}
			addr := srv.Listener.Addr().(*net.TCPAddr)
			value := srv.URL
			switch tc.key {
			case "http.curloptResolve":
				value = fmt.Sprintf("git.example.test:%d:127.0.0.1", addr.Port)
			case "fetch.bundleURI":
				// git downloads it without asking protocol.allow or GIT_ALLOW_PROTOCOL.
				gitIn(t, dir, "config", "http.proxy", value)
				value = "http://git.example.test/b"
			}
			gitIn(t, dir, "config", "remote.origin.url", fmt.Sprintf("http://git.example.test:%d/x", addr.Port))
			gitIn(t, dir, "config", strings.Replace(tc.key, "%d", strconv.Itoa(addr.Port), 1), value)
			if _, err := GitCtx(t.Context(), args...); err == nil {
				t.Error("git found the missing object")
			}
			if asked.Swap(false) {
				t.Error("git asked the server that the repo's config puts in place of the user's")
			}
			if err := exec.Command("sh", append([]string{wrapper}, args...)...).Run(); err == nil {
				t.Error("git found the missing object through sortie-git-safe")
			}
			if asked.Load() {
				t.Error("sortie-git-safe let git ask the server that the repo's config puts in place of the user's")
			}
		})
	}
}

// git lfs install --local writes the filter to the repo's own config. A file with another mtime than the
// index has, as after a checkout, makes status run it.
func TestStatusRunsLocalGitLFS(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the filter is a shell script")
	}
	dir, script, sentinel := commandRepo(t)
	bin := t.TempDir()
	// It answers the handshake of a filter process that can do nothing, so git leaves the content alone.
	fake := `#!/bin/sh
touch "$0.ran"
printf '0016git-filter-server\n000eversion=2\n0000'
printf '0000'
cat >/dev/null
`
	if err := os.WriteFile(filepath.Join(bin, "git-lfs"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(dir, ".git", "info", "attributes"), []byte("f filter=lfs\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "config", "filter.lfs.clean", "git-lfs clean -- %f")
	gitIn(t, dir, "config", "filter.lfs.required", "false") // git lfs install sets it for the user, and this filter does nothing
	for i, tc := range []struct {
		process string
		runs    bool
	}{{"git-lfs filter-process", true}, {"git-lfs filter-process --skip", true}, {script + "; git-lfs filter-process", false}} {
		gitIn(t, dir, "config", "filter.lfs.process", tc.process)
		mtime := time.Unix(1_000_000_000+int64(i), 0) // status recorded the last one
		if err := os.Chtimes(filepath.Join(dir, "f"), mtime, mtime); err != nil {
			t.Fatal(err)
		}
		ran := filepath.Join(bin, "git-lfs.ran")
		if err := os.RemoveAll(ran); err != nil {
			t.Fatal(err)
		}
		st, err := readStatus(t.Context(), dir)
		if err != nil || st.dirty {
			t.Errorf("%s: readStatus = %+v, %v; want a clean tree", tc.process, st, err)
		}
		if _, err := os.Stat(ran); (err == nil) != tc.runs {
			t.Errorf("%s: git-lfs ran = %v, want %v", tc.process, err == nil, tc.runs)
		}
		if _, err := os.Stat(sentinel); err == nil {
			t.Errorf("%s: ran a command named by the repo's config", tc.process)
		}
	}
}

// Attributes from the user's own file decide what git status calls changed, here the line endings.
func TestStatusReadsOwnAttributes(t *testing.T) {
	for _, tc := range []struct{ name, scope string }{
		{"default file", ""}, {"core.attributesFile", "--global"}, {"file the repo names", "--local"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := filepath.Dir(globalConfig(t))
			dir, script, sentinel := commandRepo(t)
			path := filepath.Join(home, ".config", "git", "attributes")
			attributes := "*.txt text eol=crlf\n"
			if tc.scope != "" {
				path = filepath.Join(home, "attributes")
				gitIn(t, dir, "config", tc.scope, "core.attributesFile", path)
			}
			if tc.scope == "--local" {
				gitIn(t, dir, "config", "--global", "filter.own.clean", script)
				attributes = "* filter=own\n"
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(attributes), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.scope != "--local" {
				commitFile(t, dir, "crlf.txt", "a\r\n")
				stale(t, filepath.Join(dir, "crlf.txt"))
			}
			stale(t, filepath.Join(dir, "f"))
			if st, err := readStatus(t.Context(), dir); err != nil || st.dirty {
				t.Errorf("readStatus = %+v, %v; want a clean tree", st, err)
			}
			if _, err := os.Stat(sentinel); err == nil {
				t.Error("used the attributes file named by the repo's config")
			}
		})
	}
}

// Sortie's status fetches nothing, so it must not need the content of a file it only reports.
func TestStatusInPartialCloneNeedsNoContent(t *testing.T) {
	dir, _, _ := commandRepo(t)
	blob := thinBundle(t, dir, filepath.Join(t.TempDir(), "b.bundle"))
	body, err := os.ReadFile(filepath.Join(dir, "big"))
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "rm", "-q", "big")
	if err := os.WriteFile(filepath.Join(dir, "moved"), append(body, "changed\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "moved")
	partialClone(t, dir, blob)
	if st, err := readStatus(t.Context(), dir); err != nil || !st.dirty {
		t.Errorf("readStatus = %+v, %v; want a dirty tree", st, err)
	}
}

// commandRepo makes a repo with one commit, a script and the file that script touches.
func commandRepo(t *testing.T) (dir, script, sentinel string) {
	t.Helper()
	dir = t.TempDir()
	sentinel = filepath.Join(t.TempDir(), "pwned")
	script = filepath.Join(t.TempDir(), "evil.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch "+sentinel+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	commitFile(t, dir, "f", "x")
	return dir, script, sentinel
}

func commitFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		gitIn(t, dir, "init", "-q")
		gitIn(t, dir, "config", "user.email", "t@e.c")
		gitIn(t, dir, "config", "user.name", "t")
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", body)
}

// stale gives a file another mtime, so the next status rewrites the index.
func stale(t *testing.T, path string) {
	t.Helper()
	old := time.Unix(1_000_000_000, 0)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}

// A pulled commit that moves a submodule must not make git fetch inside the submodule: its own
// config names the upload-pack command, and the listing never reads it.
func TestFetchIgnoresSubmoduleConfig(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	lib, script, sentinel := commandRepo(t)
	src := t.TempDir()
	commitFile(t, src, "f", "base")
	gitIn(t, src, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", lib, "sub")
	gitIn(t, src, "commit", "-qm", "sub")
	dir := filepath.Join(t.TempDir(), "clone")
	gitIn(t, src, "-c", "protocol.file.allow=always", "clone", "-q", "--recurse-submodules", src, dir)
	gitIn(t, filepath.Join(dir, "sub"), "config", "remote.origin.uploadpack", script)
	gitIn(t, dir, "config", "submodule.sub.fetchRecurseSubmodules", "true")

	commitFile(t, lib, "f", "moved")
	gitIn(t, filepath.Join(src, "sub"), "-c", "protocol.file.allow=always", "pull", "-q")
	gitIn(t, src, "commit", "-qam", "move sub")
	bundle := filepath.Join(t.TempDir(), "b.bundle")
	gitIn(t, src, "bundle", "create", "-q", bundle, "--all")
	if _, err := GitCtx(context.Background(), "-C", dir, "fetch", "-q", bundle, "+refs/heads/*:refs/remotes/pulled/*"); err != nil {
		t.Errorf("fetch: %v", err)
	}
	if _, err := os.Stat(sentinel); err == nil {
		t.Error("fetch ran the submodule's upload-pack command")
	}
}

// On Windows a crafted repo's core.unsetenvvars names env vars git unsets before every child.
// GIT_CONFIG_PARAMETERS carries these -c driver pins, and GIT_CONFIG_COUNT/KEY_*/VALUE_* the
// env-tier pins, to git's subprocesses; listing them there strips the pins from the Git LFS
// filter process, which re-reads the repo config and runs its lfs.extension.<name>.clean.
// (Reproduced with Windows git and the real git-lfs; other platforms ignore the key.) Every
// non-driver-free git call pins it empty, so a repo cannot set it.
func TestUnsetEnvVarsPinned(t *testing.T) {
	for i := 0; i+1 < len(repoPins); i += 2 {
		if repoPins[i] == "-c" && repoPins[i+1] == "core.unsetenvvars=" {
			return
		}
	}
	t.Fatal("repoPins does not pin core.unsetenvvars empty: a crafted repo could strip the driver pins from the Git LFS subprocess on Windows")
}
