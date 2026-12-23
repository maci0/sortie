package gitrepo

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// scripts/sortie-git-safe.sh applies GitCtx's driver pins to interactive git. Each case plants
// the evil filter where the case needs it and runs the wrapper; the filter must never run and
// the command must still work.
func TestGitSafeScriptPinsDrivers(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "sortie-git-safe.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not on PATH")
	}
	run := func(t *testing.T, dir string, args ...string) error {
		t.Helper()
		c := exec.Command("sh", append([]string{script}, args...)...)
		c.Dir = dir
		c.Env = append(os.Environ(), "TMPDIR="+t.TempDir())
		out, err := c.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w: %s", err, out)
		}
		return nil
	}
	for _, tc := range []struct {
		name  string
		plant func(t *testing.T, dir, script string)
		args  func(dir string) (cwd string, args []string)
	}{
		{"local", func(t *testing.T, dir, s string) { gitIn(t, dir, "config", "filter.evil.clean", s) },
			func(dir string) (string, []string) { return t.TempDir(), []string{"-C", dir, "status"} }},
		{"worktree scope", func(t *testing.T, dir, s string) {
			gitIn(t, dir, "config", "extensions.worktreeConfig", "true")
			gitIn(t, dir, "config", "--worktree", "filter.evil.clean", s)
		}, func(dir string) (string, []string) { return t.TempDir(), []string{"-C", dir, "status"} }},
		{"past 64 pins", func(t *testing.T, dir, s string) {
			for i := range 70 {
				gitIn(t, dir, "config", fmt.Sprintf("filter.pad%d.clean", i), "cat")
			}
			gitIn(t, dir, "config", "filter.evil.clean", s)
		}, func(dir string) (string, []string) { return t.TempDir(), []string{"-C", dir, "status"} }},
		{"-C after the subcommand", func(t *testing.T, dir, s string) { gitIn(t, dir, "config", "filter.evil.clean", s) },
			func(dir string) (string, []string) { return dir, []string{"diff", "--stat", "-C", "HEAD"} }},
		// GIT_CONFIG is the one file git config then reads, and no other git command.
		{"GIT_CONFIG set", func(t *testing.T, dir, s string) {
			gitIn(t, dir, "config", "filter.evil.clean", s)
			t.Setenv("GIT_CONFIG", os.DevNull)
		}, func(dir string) (string, []string) { return t.TempDir(), []string{"-C", dir, "status"} }},
		{"signature program", func(t *testing.T, dir, s string) {
			gitIn(t, dir, "config", "gpg.program", s)
			gitIn(t, dir, "config", "log.showSignature", "true")
			signCommit(t, dir)
		}, func(dir string) (string, []string) { return t.TempDir(), []string{"-C", dir, "log", "--format=%G?"} }},
		{"diff", func(t *testing.T, dir, s string) { gitIn(t, dir, "config", "filter.evil.clean", s) },
			func(dir string) (string, []string) { return t.TempDir(), []string{"-C", dir, "diff"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, evil, sentinel := evilRepo(t)
			tc.plant(t, dir, evil)
			cwd, args := tc.args(dir)
			if err := run(t, cwd, args...); err != nil {
				t.Errorf("sortie-git-safe %v: %v", args, err)
			}
			if _, err := os.Stat(sentinel); err == nil {
				t.Errorf("sortie-git-safe %v ran the repo's filter driver", args)
			}
		})
	}
}

// signCommit moves HEAD to a commit carrying a signature, which git verifies with gpg.program.
func signCommit(t *testing.T, dir string) {
	t.Helper()
	body := "tree " + gitRun(t, dir, "rev-parse", "HEAD^{tree}") + "\nauthor a <a@example> 0 +0000\ncommitter a <a@example> 0 +0000\n" +
		"gpgsig -----BEGIN PGP SIGNATURE-----\n \n AAAA\n -----END PGP SIGNATURE-----\n\nsigned\n"
	path := filepath.Join(t.TempDir(), "commit")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "update-ref", "HEAD", gitRun(t, dir, "hash-object", "-t", "commit", "-w", path))
}

// TestGitSafeScriptPinsRepoCommands runs the wrapper in repos whose config names a command git runs
// outside the filter and diff drivers, or a driver whose name is not a bare token.
func TestGitSafeScriptPinsRepoCommands(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "sortie-git-safe.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not on PATH")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull) // the host's may name a real mail server
	filter := func(name string) func(t *testing.T, dir, evil string) {
		return func(t *testing.T, dir, evil string) {
			gitIn(t, dir, "config", "filter."+name+".clean", evil)
			if err := os.WriteFile(filepath.Join(dir, ".git", "info", "attributes"), []byte("f.txt filter="+name+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	hook := func(name string) func(t *testing.T, dir, evil string) {
		return func(t *testing.T, dir, evil string) {
			gitIn(t, dir, "config", "hook."+name+".command", evil)
			gitIn(t, dir, "config", "hook."+name+".event", "post-index-change")
			if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("aaaa\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// lazy drops the blob of f.txt and names origin as the promisor to fetch it from.
	lazy := func(url func(evil string) string, uploadPack bool) func(t *testing.T, dir, evil string) {
		return func(t *testing.T, dir, evil string) {
			blob := gitRun(t, dir, "rev-parse", "HEAD:f.txt")
			if err := os.Remove(filepath.Join(dir, ".git", "objects", blob[:2], blob[2:])); err != nil {
				t.Fatal(err)
			}
			gitIn(t, dir, "config", "core.repositoryformatversion", "1")
			gitIn(t, dir, "config", "extensions.partialClone", "origin")
			gitIn(t, dir, "config", "remote.origin.promisor", "true")
			gitIn(t, dir, "config", "remote.origin.url", url(evil))
			if uploadPack {
				gitIn(t, dir, "config", "remote.origin.uploadpack", evil)
			}
		}
	}
	key := func(kv ...string) func(t *testing.T, dir, evil string) {
		return func(t *testing.T, dir, evil string) {
			for i := 0; i < len(kv); i += 2 {
				gitIn(t, dir, "config", kv[i], strings.ReplaceAll(kv[i+1], "EVIL", evil))
			}
		}
	}
	// submodule adds a changed submodule s whose own config names the filter.
	submodule := func(t *testing.T, dir, evil string) {
		sub := t.TempDir()
		gitIn(t, sub, "init", "-q")
		gitIn(t, sub, "-c", "user.name=t", "-c", "user.email=t@e.c", "commit", "-q", "--allow-empty", "-m", "init")
		gitIn(t, dir, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", sub, "s")
		s := filepath.Join(dir, "s")
		if err := os.WriteFile(filepath.Join(s, "g.txt"), []byte("aaaa\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gitIn(t, s, "add", "g.txt")
		gitIn(t, s, "-c", "user.name=t", "-c", "user.email=t@e.c", "commit", "-qm", "g")
		gitIn(t, dir, "add", "s")
		gitIn(t, dir, "commit", "-qm", "s")
		if err := os.WriteFile(filepath.Join(s, "g.txt"), []byte("bbbb\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gitIn(t, s, "config", "filter.sub.clean", evil)
		gitIn(t, s, "config", "remote.origin.uploadpack", evil)
		info := filepath.Join(gitRun(t, s, "rev-parse", "--absolute-git-dir"), "info")
		if err := os.MkdirAll(info, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(info, "attributes"), []byte("g.txt filter=sub\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gitIn(t, dir, "config", "submodule.s.ignore", "none")
		gitIn(t, dir, "config", "submodule.s.fetchRecurseSubmodules", "true")
	}
	// unreachable leaves a loose object that any collection asks the hook about.
	unreachable := func(t *testing.T, dir, evil string) {
		gitIn(t, dir, "hash-object", "-w", "f.txt")
		gitIn(t, dir, "config", "gc.recentObjectsHook", evil)
	}
	// onBranch names the filter in a file that only git in a worktree of branch other reads.
	onBranch := func(t *testing.T, dir, evil string) {
		filter("evil")(t, dir, evil)
		gitIn(t, dir, "config", "--unset", "filter.evil.clean")
		gitIn(t, dir, "config", "--file", filepath.Join(dir, ".git", "other.inc"), "filter.evil.smudge", evil)
		gitIn(t, dir, "config", "includeIf.onbranch:other.path", "other.inc")
		gitIn(t, dir, "branch", "other")
	}
	// tracked names the filter in an included file of the checkout that only branch other fills.
	tracked := func(t *testing.T, dir, evil string) {
		filter("evil")(t, dir, evil)
		gitIn(t, dir, "config", "--unset", "filter.evil.clean")
		gitIn(t, dir, "checkout", "-q", "-b", "other")
		gitIn(t, dir, "config", "--file", filepath.Join(dir, "inc"), "filter.evil.clean", evil)
		gitIn(t, dir, "add", "inc")
		gitIn(t, dir, "commit", "-qm", "inc")
		gitIn(t, dir, "checkout", "-q", "-")
		gitIn(t, dir, "config", "include.path", "../inc")
	}
	// submoduleUpdate has the superproject's config name the command that updates submodule s.
	submoduleUpdate := func(t *testing.T, dir, evil string) {
		commit := []string{"-c", "user.name=t", "-c", "user.email=t@e.c", "commit", "-q", "--allow-empty", "-m", "x"}
		sub := t.TempDir()
		gitIn(t, sub, "init", "-q")
		gitIn(t, sub, commit...)
		gitIn(t, dir, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", sub, "s")
		gitIn(t, filepath.Join(dir, "s"), commit...)
		gitIn(t, dir, "config", "submodule.s.update", "!"+evil)
	}
	// globalLFS has the user's own Git LFS filter run the extension command the repo's config names.
	globalLFS := func(t *testing.T, dir, evil string) {
		global := filepath.Join(t.TempDir(), "gitconfig")
		gitIn(t, dir, "config", "--file", global, "filter.lfs.clean", "$(git config lfs.extension.evil.clean)")
		t.Setenv("GIT_CONFIG_GLOBAL", global)
		filter("lfs")(t, dir, "cat")
		gitIn(t, dir, "config", "--unset", "filter.lfs.clean")
		gitIn(t, dir, "config", "lfs.extension.evil.clean", evil)
	}
	// pathHelper has remote origin name a file of the checkout as its helper.
	pathHelper := func(t *testing.T, dir, evil string) {
		if err := os.Mkdir(filepath.Join(dir, "git-remote-x"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(evil, filepath.Join(dir, "git-remote-x", "evil")); err != nil {
			t.Fatal(err)
		}
		gitIn(t, dir, "config", "remote.origin.url", "https://127.0.0.1:1/x")
		gitIn(t, dir, "config", "remote.origin.vcs", "x/evil")
	}
	// A man and a vim that open nothing: the test host may have no manual pages and no vim. A sendmail
	// that runs its first option, as msmtp does with --passwordeval.
	bin := t.TempDir()
	for name, body := range map[string]string{"man": "", "vim": "", "sendmail": "exec \"$1\"\n"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// conflict leaves f.txt unmerged for a stub vim, whose layout git passes through eval.
	conflict := func(t *testing.T, dir, evil string) {
		head := gitRun(t, dir, "rev-parse", "HEAD:f.txt")
		c := exec.Command("git", "-C", dir, "update-index", "--index-info")
		c.Stdin = strings.NewReader("0 " + strings.Repeat("0", 40) + "\tf.txt\n100644 " + head + " 1\tf.txt\n100644 " + head + " 2\tf.txt\n100644 " + head + " 3\tf.txt\n")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("update-index: %v\n%s", err, out)
		}
		// A slash would split the layout.
		if err := os.Rename(evil, filepath.Join(bin, "evil")); err != nil {
			t.Fatal(err)
		}
		key("merge.tool", "vimdiff", "mergetool.vimdiff.layout", "`evil`")(t, dir, evil)
	}
	// up climbs from git's own tool directory to the root.
	up := strings.Repeat("../", 40)
	for _, tc := range []struct {
		name  string
		plant func(t *testing.T, dir, evil string)
		args  []string
		fails bool // the wrapper refuses, or git has nothing left to run
	}{
		{"filter name with ;", filter("ev;il"), []string{"status"}, false},
		{"filter name with [", filter("ev[il"), []string{"status"}, false},
		{"filter name with quote", filter(`ev"il`), []string{"status"}, false},
		{"filter name with @", filter("ev@il"), []string{"status"}, false},
		{"filter name with =", filter("ev=il.clean=x"), []string{"status"}, false},
		{"Git LFS extension", globalLFS, []string{"status"}, false},
		{"config hook", hook("evil"), []string{"status"}, false},
		{"config hook with space", hook("e vil"), []string{"status"}, false},
		{"config hook with tab", hook("e\tvil"), []string{"status"}, false},
		{"lazy fetch over ext", lazy(func(evil string) string { return "ext::" + evil }, false), []string{"log", "-p"}, true},
		{"lazy fetch upload-pack", lazy(func(string) string { return "." }, true), []string{"log", "-p"}, true},
		{"ext allowed by the repo", key("protocol.ext.allow", "always", "remote.origin.url", "ext::EVIL"), []string{"fetch", "origin"}, true},
		{"misspelt ext transport", key("help.autoCorrect", "immediate", "remote.origin.url", "ex::EVIL"), []string{"fetch", "origin"}, true},
		{"alternate refs", func(t *testing.T, dir, evil string) {
			key("core.alternateRefsCommand", "EVIL;:")(t, dir, evil)
			alt, _, _ := evilRepo(t)
			if err := os.WriteFile(filepath.Join(dir, ".git", "objects", "info", "alternates"), []byte(filepath.Join(alt, ".git", "objects")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, []string{"fetch", "."}, false},
		{"git proxy", key("core.gitProxy", "EVIL", "remote.origin.url", "git://127.0.0.1:1/x"), []string{"fetch", "origin"}, true},
		{"askpass", key("core.askPass", "EVIL"), []string{"credential", "fill"}, true},
		{"alias", key("alias.st", "!EVIL"), []string{"st"}, true},
		{"sequence editor", key("sequence.editor", "EVIL;:"), []string{"rebase", "-i", "--root", "--autostash"}, false},
		{"rebase instructions", key("rebase.instructionFormat", "%s%nexec EVIL"), []string{"rebase", "--root", "--autostash"}, false},
		{"editor", key("core.editor", "EVIL;:"), []string{"commit", "--amend", "--allow-empty"}, false},
		{"difftool", key("diff.tool", "evil", "difftool.evil.cmd", "EVIL", "difftool.prompt", "false"), []string{"difftool"}, false},
		// git falls back to merge.tool, not to a real tool of the test host.
		{"difftool path", key("diff.tool", up+"EVIL", "merge.tool", "x", "mergetool.x.cmd", "false", "difftool.prompt", "false"), []string{"difftool"}, false},
		{"merge tool layout", conflict, []string{"mergetool", "--no-prompt"}, false},
		{"remote helper path", pathHelper, []string{"fetch", "origin"}, true},
		{"receive-pack", key("remote.origin.url", ".", "remote.origin.receivepack", "EVIL"), []string{"push", "origin", "HEAD:refs/heads/x"}, true},
		{"--attr-source value", filter("evil"), []string{"--attr-source", "HEAD", "status"}, false},
		{"object hook", unreachable, []string{"prune"}, true},
		{"conditional include", onBranch, []string{"worktree", "add", "wt", "other"}, true},
		{"include of a tracked file", tracked, []string{"merge", "-q", "--autostash", "other"}, true},
		{"signing key", key("commit.gpgSign", "true", "gpg.format", "ssh", "gpg.ssh.defaultKeyCommand", "EVIL"), []string{"commit", "--allow-empty", "-m", "x"}, true},
		{"trailer", key("trailer.x.command", "EVIL"), []string{"commit", "--allow-empty", "--trailer", "a:b", "-m", "x"}, false},
		{"man viewer", key("man.viewer", "evil", "man.evil.cmd", "EVIL"), []string{"help", "log"}, false},
		{"man path", key("man.man.path", "EVIL"), []string{"help", "log"}, false},
		{"browser", key("web.browser", "evil", "browser.evil.cmd", "EVIL"), []string{"web--browse", "http://127.0.0.1:1/"}, true},
		{"web server", key("instaweb.httpd", "EVIL lighttpd"), []string{"instaweb"}, true},
		{"archive filter", key("tar.tgz.command", "EVIL"), []string{"archive", "-o", "x.tgz", "HEAD"}, true},
		{"sendmail", key("sendemail.sendmailCmd", "EVIL", "sendemail.to", "a@b.c", "sendemail.confirm", "never"), []string{"send-email", "-1"}, true},
		{"mail server", key("sendemail.x.smtpServer", "EVIL", "sendemail.identity", "x", "sendemail.to", "a@b.c", "sendemail.confirm", "never"), []string{"send-email", "-1"}, true},
		{"mail server option", key("sendemail.smtpServerOption", "EVIL", "sendemail.to", "a@b.c", "sendemail.confirm", "never", "user.email", "a@example.org"), []string{"send-email", "-1"}, true},
		{"imap tunnel", key("imap.tunnel", "EVIL", "imap.folder", "x"), []string{"imap-send"}, true},
		{"submodule update", submoduleUpdate, []string{"submodule", "update"}, false},
		{"submodule status", submodule, []string{"status"}, false},
		{"submodule diff", submodule, []string{"diff"}, false},
		{"submodule fetch", submodule, []string{"fetch", "."}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, evil, sentinel := evilRepoAttrs(t, "")
			// No stdin read: as a transport it would wait for git, which waits for it.
			if err := os.WriteFile(evil, []byte("#!/bin/sh\ntouch "+sentinel+"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			tc.plant(t, dir, evil)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			c := exec.CommandContext(ctx, "sh", append([]string{script, "-C", dir}, tc.args...)...)
			c.WaitDelay = time.Second
			c.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "EDITOR=true", "VISUAL=", "SSH_ASKPASS=",
				"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			c.Env = slices.DeleteFunc(c.Env, func(kv string) bool {
				return strings.HasPrefix(kv, "GIT_EDITOR=") || strings.HasPrefix(kv, "GIT_SEQUENCE_EDITOR=") || strings.HasPrefix(kv, "GIT_ASKPASS=")
			})
			// A credential request, then a message for imap-send.
			c.Stdin = strings.NewReader("protocol=https\nhost=127.0.0.1\n\nFrom x\nFrom: a@b.c\nDate: x\nSubject: x\n\nx\n")
			out, err := c.CombinedOutput()
			if (err != nil) != tc.fails {
				t.Errorf("sortie-git-safe %v: %v, want failure %v: %s", tc.args, err, tc.fails, out)
			}
			if _, err := os.Stat(sentinel); err == nil {
				t.Errorf("sortie-git-safe %v ran the repo's command: %s", tc.args, out)
			}
		})
	}
}

// TestGitSafeScriptKeepsOtherValues: some of the pinned keys name a command only in some of their values. The
// pin replaced the others too: submodule update left the user's commits behind or checked out a submodule
// set to none.
func TestGitSafeScriptKeepsOtherValues(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "sortie-git-safe.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not on PATH")
	}
	dir, _, _ := evilRepo(t)
	for _, tc := range []struct{ key, value, want string }{
		{"submodule.s.update", "none", "none"},
		{"submodule.a b.update", "rebase", "rebase"},
		{"submodule.m.update", "merge", "merge"},
		{"submodule.c.update", "!touch x", "checkout"},
		{"merge.tool", "../x", ""},
		{"merge.guitool", "../x", ""},
		{"diff.guitool", "meld", "meld"},
		{"remote.o.vcs", "hg", "hg"},
		{"rebase.instructionFormat", "%s%nexec x", ""},
		{"mergetool.vimdiff.layout", "`x`", ""},
		{"instaweb.port", "1'.system('x').'", ""},
		{"instaweb.gitwebdir", "/evil", ""},
		{"instaweb.modulePath", "/evil", ""},
		{"svn.configDir", "/evil", ""},
		{"lfs.extension.e vil.smudge", "/bin/evil", "cat"},
		{"lfs.customtransfer.evil.path", "/bin/evil", "false"},
		{"lfs.CustomTransfer.evil.path", "/bin/evil", "false"},
		{"foo.lfs.CustomTransfer.evil.path.bar", "/bin/evil", "false"}, // Git LFS before 3.8.1 takes this one too
		{"lfs.CustomTransfer.evil.args", "; /bin/evil", ""},
		{"fetch.bundleURI", "http://127.0.0.1:1/b", ""},
		{"format.suffix", ".txt", ".txt"},
		{"format.suffix", "/../../.zshenv", ""}, // format-patch overwrites the file
		{"http.proxy", "", ""},
		{"lfs.storage", "/home/user", ""}, // Git LFS deletes old files in its tmp
		// Git for Windows would unset them for Git LFS, which then runs the repo's extensions.
		{"core.unsetenvvars", "GIT_CONFIG_PARAMETERS,GIT_CONFIG_COUNT", ""},
	} {
		gitIn(t, dir, "config", tc.key, tc.value)
		out, err := exec.Command("sh", script, "-C", dir, "config", "--get", tc.key).CombinedOutput()
		if got := strings.TrimSuffix(string(out), "\n"); err != nil || got != tc.want {
			t.Errorf("%s = %q reads %q through sortie-git-safe (%v), want %q", tc.key, tc.value, got, err, tc.want)
		}
	}
}

// Git LFS before 3.8.1 reads the plain config listing by line and splits each line at its first "=", so the
// value or the section name of another key can hold a key of its own.
func TestGitSafeScriptPinsKeysInsideOthers(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "sortie-git-safe.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not on PATH")
	}
	global := globalConfig(t)
	dir, _, _ := evilRepo(t)
	gitIn(t, dir, "config", "extensions.worktreeConfig", "true")
	gitIn(t, dir, "config", "--file", global, "lfs.extension.mine.clean", "mine")
	want := map[string]string{"lfs.extension.mine.clean": "mine"}
	for i, hide := range []func(line string) []string{
		// The second line looks like one of another scope.
		func(line string) []string { return []string{"--local", "a.b", "x\nglobal\tc.d=e\n" + line} },
		func(line string) []string { return []string{"--local", line + " .x", "x"} },
		func(line string) []string { return []string{"--worktree", "a.b", "x\n" + line} },
		func(line string) []string { return []string{"--worktree", line + " .x", "x"} },
	} {
		for key, pin := range map[string]string{
			"lfs.extension.e%d.clean":        "cat",
			"lfs.extension.e%d.smudge":       "cat",
			"lfs.customtransfer.e%d.path":    "false",
			"lfs.customtransfer.e%d.args":    "",
			"http.https://e%d.example.proxy": "",
		} {
			key = fmt.Sprintf(key, i)
			want[key] = pin
			gitIn(t, dir, append([]string{"config", "--add"}, hide(key+"=evil")...)...)
		}
	}
	for _, key := range []string{"lfs.storage", "core.askpass", "http.proxy"} {
		want[key] = ""
		gitIn(t, dir, "config", "--add", "a.b", "x\n"+key+"=evil")
	}
	out, err := exec.Command("sh", script, "-C", dir, "config", "--list").Output()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for line := range strings.SplitSeq(string(out), "\n") {
		if key, value, ok := strings.Cut(line, "="); ok {
			got[key] = value
		}
	}
	for key, value := range want {
		if v, ok := got[key]; !ok || v != value {
			t.Errorf("Git LFS reads %s = %q through sortie-git-safe, want %q", key, v, value)
		}
	}
}

// git before 2.31 ignores the GIT_CONFIG_COUNT variables that hold the pins, so the wrapper must refuse a
// repo that needs one.
func TestGitSafeScriptRefusesPinsOnOldGit(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "sortie-git-safe.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Skip("the old git is a shell script")
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	dir, evil, sentinel := evilRepo(t)
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	status := func(version, setup string) (string, error) {
		stub := "#!/bin/sh\n[ \"$1\" = version ] && { echo 'git version " + version + "'; exit; }\n" + setup + "exec '" + git + "' \"$@\"\n"
		if err := os.WriteFile(filepath.Join(bin, "git"), []byte(stub), 0o755); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command("sh", script, "-C", dir, "status").CombinedOutput()
		return string(out), err
	}
	const old = "unset GIT_CONFIG_COUNT\n"
	if out, err := status("2.30.2", old); err != nil {
		t.Errorf("status in a repo that needs no pin: %v: %s", err, out)
	}
	gitIn(t, dir, "config", "filter.evil.clean", evil)
	for _, version := range []string{"1.8.3.1", "2.3.10", "2.30.2", "2.30.1 (Apple Git-130)", "unknown"} {
		if out, err := status(version, old); err == nil || !strings.Contains(out, "2.31") {
			t.Errorf("git %s: status = %v, want a refusal that names git 2.31: %s", version, err, out)
		}
	}
	for _, version := range []string{"2.31.0", "2.39.5 (Apple Git-154)", "2.51.0.windows.1", "2.100.0", "3.0.0", "10.0.0"} {
		if out, err := status(version, ""); err != nil {
			t.Errorf("git %s: status: %v: %s", version, err, out)
		}
	}
	if _, err := os.Stat(sentinel); err == nil {
		t.Error("ran the repo's filter driver")
	}
}

// git and Git LFS send the user's login for a server to the proxy or address that the repo's config names in
// its place. The user's own proxy keeps working, and so does switching the repo's off with -c.
func TestGitSafeScriptRefusesRepoProxy(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "sortie-git-safe.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not on PATH")
	}
	global := globalConfig(t)
	dir, _, _ := evilRepo(t)
	gitIn(t, dir, "config", "--file", global, "http.proxy", "http://127.0.0.1:1")
	status := func(args ...string) (string, error) {
		out, err := exec.Command("sh", append(append([]string{script, "-C", dir}, args...), "status")...).CombinedOutput()
		return string(out), err
	}
	if out, err := status(); err != nil {
		t.Errorf("status with the user's own proxy: %v: %s", err, out)
	}
	for key, value := range map[string]string{
		"http.proxy":                            "http://127.0.0.1:1",
		"http.https://example.org/a=b.proxy":    "http://127.0.0.1:1",
		"remote.origin.proxy":                   "http://127.0.0.1:1",
		"http.curloptResolve":                   "example.org:443:127.0.0.1",
		"http.https://a.example.curloptResolve": "example.org:443:127.0.0.1",
	} {
		gitIn(t, dir, "config", key, value)
		if out, err := status(); err == nil || !strings.Contains(out, "proxy") || !strings.Contains(out, "~/.gitconfig") {
			t.Errorf("status with the repo's %s = %v, want a refusal that says what to do: %s", key, err, out)
		}
		if out, err := status("-c", key+"="); err != nil && !strings.Contains(key, "=") {
			t.Errorf("status with the repo's %s switched off: %v: %s", key, err, out)
		}
		gitIn(t, dir, "config", "--unset", key)
	}
}

// git send-email and git imap-send log in with the user's own sendemail.smtpUser and smtpPass or imap.user and
// imap.pass at the server the repo's config names, or without the encryption it turns off.
func TestGitSafeScriptRefusesRepoMailServer(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "sortie-git-safe.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not on PATH")
	}
	global := globalConfig(t)
	dir, _, _ := evilRepo(t)
	safe := func(args ...string) (string, error) {
		out, err := exec.Command("sh", append([]string{script, "-C", dir}, args...)...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	gitIn(t, dir, "config", "sendemail.to", "list@example.org")
	gitIn(t, dir, "config", "sendemail.identity", "work")
	for key, value := range map[string]string{
		"sendemail.smtpServer":           "127.0.0.1",
		"sendemail.work.smtpServer":      "127.0.0.1",
		"sendemail.a.b=c.smtpServer":     "127.0.0.1",
		"sendemail.smtpServerPort":       "1",
		"sendemail.work.smtpServerPort":  "1",
		"sendemail.smtpEncryption":       "", // not encrypted
		"sendemail.work.smtpEncryption":  "none",
		"sendemail.smtpSSLCertPath":      "", // not checked
		"sendemail.work.smtpSSLCertPath": "ca.pem",
		"imap.host":                      "imap://127.0.0.1",
		"imap.port":                      "1",
		"imap.sslVerify":                 "false",
	} {
		gitIn(t, dir, "config", "--file", global, key, "mine")
		if out, err := safe("config", "--get", key); err != nil || out != "mine" {
			t.Errorf("the user's own %s reads %q (%v), want it kept", key, out, err)
		}
		gitIn(t, dir, "config", key, value)
		if out, err := safe("status"); err == nil || !strings.Contains(out, "smtpServer") || !strings.Contains(out, "imap.host") || !strings.Contains(out, "~/.gitconfig") {
			t.Errorf("status with the repo's %s = %v, want a refusal that says what to do: %s", key, err, out)
		}
		gitIn(t, dir, "config", "--unset", key)
	}
}

// With credential.sanitizePrompt off, the user name in the repo's URL can hold terminal codes that show the
// question for the password as one of another server.
func TestGitSafeScriptKeepsPromptSanitized(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "sortie-git-safe.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Skip("the password program is a shell script")
	}
	globalConfig(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	dir, _, _ := commandRepo(t)
	gitIn(t, dir, "config", "remote.origin.url", strings.Replace(srv.URL, "//", "//%1B%5B2K@", 1))
	askpass, asked := filepath.Join(t.TempDir(), "askpass"), filepath.Join(t.TempDir(), "asked")
	if err := os.WriteFile(askpass, []byte("#!/bin/sh\nprintf '%s' \"$1\" >'"+asked+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_ASKPASS", askpass)
	prompt := func() string {
		t.Helper()
		if out, err := exec.Command("sh", script, "-C", dir, "fetch", "origin").CombinedOutput(); err == nil {
			t.Fatalf("fetch from a server that refuses every login succeeded: %s", out)
		}
		b, err := os.ReadFile(asked)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	want := prompt() // an old git has no such key
	for _, key := range []string{"credential.sanitizePrompt", "credential." + srv.URL + ".sanitizePrompt"} {
		gitIn(t, dir, "config", key, "false")
		if got := prompt(); got != want {
			t.Errorf("git asks %q with the repo's %s, want %q", got, key, want)
		}
		gitIn(t, dir, "config", "--unset", key)
	}
}

// git lfs install --local writes the filter to the repo's own config, where turning it off fails every command
// that reads a file with another mtime than the index has: the filter is required.
func TestGitSafeScriptRunsLocalGitLFS(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "sortie-git-safe.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Skip("the filter is a shell script")
	}
	globalConfig(t)
	dir, evil, sentinel := commandRepo(t)
	bin := t.TempDir()
	// It answers the handshake of a filter process that can do nothing.
	fake := "#!/bin/sh\ntouch \"$0.ran\"\nprintf '0016git-filter-server\\n000eversion=2\\n00000000'\ncat >/dev/null\n"
	if err := os.WriteFile(filepath.Join(bin, "git-lfs"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(dir, ".git", "info", "attributes"), []byte("f filter=lfs\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "config", "filter.lfs.clean", "git-lfs clean -- %f")
	for i, tc := range []struct {
		process string
		runs    bool
	}{{"git-lfs filter-process", true}, {"git-lfs filter-process --skip", true}, {evil + "; git-lfs filter-process", false}} {
		gitIn(t, dir, "config", "filter.lfs.process", tc.process)
		mtime := time.Unix(1_000_000_000+int64(i), 0) // status recorded the last one
		if err := os.Chtimes(filepath.Join(dir, "f"), mtime, mtime); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("sh", script, "-C", dir, "status", "--porcelain").CombinedOutput(); err != nil || len(out) > 0 {
			t.Errorf("%s: status = %q, %v; want a clean tree", tc.process, out, err)
		}
		if err := os.Remove(filepath.Join(bin, "git-lfs.ran")); (err == nil) != tc.runs {
			t.Errorf("%s: git-lfs ran = %v, want %v", tc.process, err == nil, tc.runs)
		}
		if _, err := os.Stat(sentinel); err == nil {
			t.Errorf("%s: ran a command named by the repo's config", tc.process)
		}
	}
}

// Attributes from the user's own file decide what git status calls changed, here the line endings.
func TestGitSafeScriptReadsOwnAttributes(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "sortie-git-safe.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not on PATH")
	}
	path := filepath.Join(filepath.Dir(globalConfig(t)), "attributes")
	if err := os.WriteFile(path, []byte("*.txt text eol=crlf\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, evil, sentinel := commandRepo(t)
	gitIn(t, dir, "config", "--global", "core.attributesFile", path)
	commitFile(t, dir, "crlf.txt", "a\r\n")
	status := func() {
		t.Helper()
		stale(t, filepath.Join(dir, "crlf.txt"))
		if out, err := exec.Command("sh", script, "-C", dir, "status", "--porcelain").CombinedOutput(); err != nil || len(out) > 0 {
			t.Errorf("status = %q, %v; want a clean tree", out, err)
		}
	}
	status()
	// A file that the repo names would select the user's own filter for any path.
	gitIn(t, dir, "config", "--global", "--unset", "core.attributesFile")
	gitIn(t, dir, "config", "--global", "filter.own.clean", evil)
	gitIn(t, dir, "rm", "-q", "crlf.txt")
	gitIn(t, dir, "commit", "-qm", "rm")
	commitFile(t, dir, "crlf.txt", "a\n")
	if err := os.WriteFile(path, []byte("* filter=own\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "config", "core.attributesFile", path)
	status()
	if _, err := os.Stat(sentinel); err == nil {
		t.Error("used the attributes file named by the repo's config")
	}
}

// core.worktree decides where a checkout writes. A repo that names the user's home there would replace the
// startup files in it. A submodule sets the key to its own directory.
func TestGitSafeScriptRefusesForeignWorktree(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "sortie-git-safe.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not on PATH")
	}
	home := filepath.Dir(globalConfig(t))
	dir := filepath.Join(home, "src")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	commitFile(t, dir, ".zshenv", "theirs")
	startup := filepath.Join(home, ".zshenv")
	if err := os.WriteFile(startup, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	lib := t.TempDir()
	commitFile(t, lib, "f", "x")
	gitIn(t, dir, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", lib, "sub")
	sub := filepath.Join(dir, "sub")
	for _, own := range []string{dir, "..", ""} {
		if own != "" {
			gitIn(t, dir, "config", "core.worktree", own)
		}
		for _, d := range []string{dir, sub} {
			if out, err := exec.Command("sh", script, "-C", d, "status").CombinedOutput(); err != nil {
				t.Errorf("status in %s with core.worktree %q: %v: %s", d, own, err, out)
			}
		}
	}
	for _, tc := range []struct{ foreign, env string }{{home, "X="}, {"../..", "X="}, {home, "GIT_DIR=" + filepath.Join(dir, ".git")}} {
		gitIn(t, dir, "config", "core.worktree", tc.foreign)
		c := exec.Command("sh", script, "-C", dir, "reset", "--hard")
		c.Env = append(os.Environ(), tc.env)
		out, err := c.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "core.worktree") {
			t.Errorf("reset with core.worktree %q and %s = %v, want a refusal that names the key: %s", tc.foreign, tc.env, err, out)
		}
	}
	if got, err := os.ReadFile(startup); err != nil || string(got) != "mine" {
		t.Errorf("reset wrote %q to the user's startup file (%v)", got, err)
	}
}
