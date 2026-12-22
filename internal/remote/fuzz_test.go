package remote

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// FuzzRenderVarsQuoting fuzzes Render (with Quote/Path), the sole quoting
// boundary between operator/session-controlled strings (repo, branch, git
// identity, workdir, forwarded gauntlet args) and the login shell that
// sources the rendered vars file on the machine. A quoting miss is remote
// command execution by a crafted branch name, git identity or gauntlet
// argument, so the harness crosses the real trust boundary: it runs the
// rendered output under bash with a fixed probe and requires every
// variable and argument back byte-identical (after Path's documented ~
// expansion). A breakout changes a value, the value count or the output,
// all asserted. Quote is POSIX single-quoting, valid in bash and zsh;
// bash is the in-tree oracle (see TestRunScript).
func FuzzRenderVarsQuoting(f *testing.F) {
	machineOnly(f)
	add := func(id, dir, repo, branch, workdir, gn, ge, release, a1, a2 string, have, keep, cloud bool) {
		f.Add(id, dir, repo, branch, workdir, gn, ge, release, a1, a2, have, keep, cloud)
	}
	add("20261207-150405", "~/.sortie/20261207-150405", "o/r", "main", "~/work", "O'Brien", "o@example.com", "~/.sortie-release",
		"-r", "--x=$(touch pwned)", true, false, true)
	add("id1", "~/.sortie/id1", "o/r", "it's a branch", "~", "a b", "e@x", "~",
		"it's quoted", "`touch pwned`", false, true, false)
	add("", "~", "", "", "~/", "", "", "",
		"", "", false, false, false)
	add("a\nb", "/abs/path", "o/r", "-dash", "/w", "a\rb", "g\te", "~/a'b",
		"a\nb", "; touch pwned; echo '", true, true, true)
	add("~/.sortie/x", "~/a b", "own'er/repo", "feat/$(id)", "~/caf\u00e9", "\u202eevil", "e", "/abs",
		"=cmd", "a\\", true, false, false)
	add("'", "'", "'", "'", "'", "'", "'", "'",
		"'", "''", false, false, false)
	add("%s%d%n", "/tmp/%s", "o/r", "b", "/w", "100%", "e", "~/.r",
		"%s", "$(touch pwned)'\"`touch pwned2`\"", true, true, false)
	add("\xff\xfe", "/r\xffepo", "o/r", "br\xc3\x28", "/w\x80", "n\xff", "e", "~/x\xff",
		"\xff", "a\x01b", false, false, true)

	bashPath, bashErr := exec.LookPath("bash")
	f.Fuzz(func(t *testing.T, id, dir, repo, branch, workdir, gn, ge, release, a1, a2 string, have, keep, cloud bool) {
		if bashErr != nil {
			t.Skipf("bash: %v", bashErr)
		}
		fields := []string{id, dir, repo, branch, workdir, gn, ge, release, a1, a2}
		for _, s := range fields {
			// NUL cannot cross execve argv (nor appear in a CLI arg or
			// git field), so bash can never receive it; skip, not fail.
			if len(s) > 1024 || strings.ContainsRune(s, 0) {
				return
			}
		}
		vars := Vars{ID: id, Dir: dir, Repo: repo, Branch: branch, Workdir: workdir,
			GitName: gn, GitEmail: ge, HaveKey: have, Keep: keep, Cloud: cloud,
			Release: release, Args: []string{a1, a2}}
		rendered := vars.Render()
		// Probe: print each scalar, then each arg, NUL-separated. printf
		// reuses the format per operand, so one call covers the scalars.
		script := string(rendered) +
			`printf '%s\0' "$ID" "$D" "$REPO" "$BRANCH" "$WORKDIR" "$GN" "$GE" "$HAVE_KEY" "$KEEP" "$CLOUD" "$RELEASE"` + "\n" +
			`for a in "${ARGS[@]}"; do printf '%s\0' "$a"; done` + "\n"
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bashPath, "-c", script)
		cmd.Env = []string{"HOME=/home/fuzz", "PATH=/usr/bin:/bin"}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("rendered vars failed to run under bash: %v\n%s", err, rendered)
		}
		opt := func(on bool) string {
			if on {
				return "1"
			}
			return ""
		}
		wantPath := func(p string) string {
			if p == "~" {
				return "/home/fuzz"
			}
			if rest, ok := strings.CutPrefix(p, "~/"); ok {
				return "/home/fuzz/" + rest
			}
			return p
		}
		want := []string{id, wantPath(dir), repo, branch, wantPath(workdir), gn, ge,
			opt(have), opt(keep), opt(cloud), wantPath(release), a1, a2}
		parts := strings.Split(string(out), "\x00")
		if len(parts) != len(want)+1 || parts[len(parts)-1] != "" {
			t.Fatalf("probe returned %d values, want %d (quoting breakout?)\nrendered:\n%s\nout: %q", len(parts)-1, len(want), rendered, out)
		}
		for i := range want {
			if parts[i] != want[i] {
				t.Fatalf("value %d round-trip mismatch: got %q want %q\nrendered:\n%s", i, parts[i], want[i], rendered)
			}
		}
	})
}

// FuzzQuoteAndRender fuzzes Quote/Path/Vars.Render, the shell-quoting boundary
// for every value a session sends to the remote login shell. Vars values come
// from CLI flags, a cloned repo's branch name, git config and the on-disk
// session file, so a quoting miss is remote command injection. The oracle is
// real bash (like TestRenderRoundTripThroughBash): every sourced field must
// come back byte-identical, ~ and ~/ expanded to $HOME exactly as Path
// promises, and no injected file created.
func FuzzQuoteAndRender(f *testing.F) {
	for _, s := range []string{
		"plain",
		"a'b",
		"$(touch pwned)",
		"`touch pwned`",
		"a b;touch pwned",
		"~",
		"~/repo",
		"~/a'b $(touch pwned)",
		"~root/x",
		"$HOME/x",
		"a\ntouch pwned",
		"a\rb",
		"\x00nul", // bash C strings truncate at NUL; harness still checks Quote form + no pwned
		"'quoted'",
		"back\\slash",
		"*.glob?",
		"=leadingequals",
		"café/日本",
		"",
		"/abs/path with 'quote' and $(dollar)",
	} {
		f.Add(s, "o/r", "fea'ture")
		f.Add("~/w ork", s, s)
	}
	f.Fuzz(func(t *testing.T, s, repo, branch string) {
		if len(s) > 512 || len(repo) > 512 || len(branch) > 512 {
			return
		}
		home := t.TempDir()
		dir := filepath.Join(home, "d")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		expand := func(p string) string {
			if p == "~" {
				return home
			}
			if rest, ok := strings.CutPrefix(p, "~/"); ok {
				return home + "/" + rest
			}
			return p
		}
		vars := Vars{
			ID: s, Dir: s, Repo: repo, Branch: branch, Workdir: s,
			GitName: s, GitEmail: repo, Release: s,
			Args: []string{s, repo, branch},
		}
		rendered := vars.Render()
		// Structural invariants, independent of bash: Quote is exactly
		// single-quote wrapped with '\'' escaping; Path only unfolds a
		// leading ~ or ~/.
		if want := "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"; Quote(s) != want {
			t.Fatalf("Quote(%q) = %q, want %q", s, Quote(s), want)
		}
		if p := Path(s); p != Quote(s) && p != `"$HOME"` && p != `"$HOME"/`+Quote(strings.TrimPrefix(s, "~/")) {
			t.Fatalf("Path(%q) = %q, not Quote or $HOME form", s, p)
		}
		if _, err := exec.LookPath("bash"); err != nil {
			return
		}
		if strings.ContainsRune(s+repo+branch, '\x00') {
			// Production sources (argv, env, paths, git refs) are NUL-free
			// by construction; bash cannot source a NUL-bearing file.
			// Quote's form is pinned above.
			return
		}
		if err := os.WriteFile(filepath.Join(dir, "vars"), rendered, 0o600); err != nil {
			t.Fatal(err)
		}
		script := ". \"$1/vars\"\n" +
			"for v in \"$ID\" \"$D\" \"$REPO\" \"$BRANCH\" \"$WORKDIR\" \"$GN\" \"$GE\" \"$RELEASE\" \"${ARGS[@]}\"; do printf '%s\\0' \"$v\"; done\n"
		cmd := exec.Command("bash", "-c", script, "bash", dir)
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("bash sourcing Render() for (%q,%q,%q): %v\n%s\nrendered:\n%s", s, repo, branch, err, out, rendered)
		}
		wantFields := []string{s, expand(s), repo, branch, expand(s), s, repo, expand(s), s, repo, branch}
		want := strings.Join(wantFields, "\x00") + "\x00"
		if string(out) != want {
			t.Fatalf("Render() round-trip (%q,%q,%q):\ngot %q\nwant %q\nrendered:\n%s", s, repo, branch, out, want, rendered)
		}
		for _, p := range []string{
			filepath.Join(home, "pwned"), filepath.Join(dir, "pwned"), filepath.Join(home, "d", "pwned"),
		} {
			if _, err := os.Stat(p); err == nil {
				t.Fatalf("Render() (%q,%q,%q) executed injected touch (%s):\n%s", s, repo, branch, p, rendered)
			}
		}
	})
}
