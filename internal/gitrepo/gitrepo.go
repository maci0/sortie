// Package gitrepo checks that the local repo is ready for a remote run and reads its GitHub identity.
package gitrepo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/maci0/sortie/internal/execctx"
	"github.com/maci0/sortie/internal/textbound"
)

// gitTimeout bounds one local git call so a hung or prompting git
// (credential ask, lock wait) cannot block forever.
const gitTimeout = time.Minute

// maxGitOutputBytes caps one git call's captured stdout (stderr is capped at
// textbound.ErrorSnippetBytes). Output is paths, SHAs and status lines; a
// runaway git must not grow this process without limit until the timeout.
const maxGitOutputBytes = 32 << 20

// SafeConfigArgs returns a copy (so callers cannot mutate the shared pin) of
// safeGitConfig for a caller that runs git where no repo is open yet: the clone
// of Sortie Manager.
func SafeConfigArgs() []string { return append([]string{}, safeGitConfig...) }

// safeGitConfig pins off repo-local keys naming a command git would run
// while only reading the repo: core.fsmonitor (status in a cloned repo),
// core.pager, credential helpers, core.sshCommand and hooks (fetch/log
// paths). -c beats local config and GIT_CONFIG_* env, so a crafted
// .git/config cannot run code when the operator only inspects a checkout.
// url.<base>.insteadOf can turn the path a fetch names into any URL, so
// ext:: (a command) and git:// (core.gitProxy, where the repo's value wins
// over -c) are refused, help.autoCorrect may not turn ex:: into ext::, and
// core.askPass is cleared. protocol.allow=user keeps local path transports. A
// fetch also asks core.alternateRefsCommand for refs, starts maintenance
// (gc.recentObjectsHook, and gc.pruneExpire decides what it deletes),
// fetches in submodules, whose own config driverOverrides does not list, and
// downloads fetch.bundleURI whatever protocols are allowed.
// diff.external and core.attributesFile cover attribute-driven external diff. The
// user's own attributes file stays: it decides what status calls changed. Per-driver commands (filter.<name>.clean on status/add,
// diff.<name>.textconv on diff) need a concrete name, since git 2.43
// ignores a wildcard "-c filter.*.clean=": GitCtx appends driverOverrides.
// hooksPath/attributesFile use os.DevNull (NUL on Windows): a literal
// /dev/null is relative on Windows, where a crafted repo could plant a
// dev/null hooks dir.
// core.unsetenvvars (Windows only) names env vars git unsets before every
// child: a repo that lists GIT_CONFIG_PARAMETERS (which carries these -c pins
// to children) or GIT_CONFIG_COUNT/KEY_*/VALUE_* strips them from the Git LFS
// filter process, which re-reads the config and runs the repo's
// lfs.extension.<name>.clean. Pinned empty so the repo cannot set it.
var safeGitConfig = append(append([]string{}, repoPins...), userPins...)

// userPins also turn off the user's own setting. gitCmd leaves them out once
// driverOverrides has read the config: it adds the pin if the repo sets the key.
var userPins = []string{
	"-c", "credential.helper=",
	"-c", "core.attributesFile=" + os.DevNull,
}

var repoPins = []string{
	"-c", "core.fsmonitor=false",
	"-c", "core.pager=cat",
	"-c", "core.hooksPath=" + os.DevNull,
	"-c", "core.unsetenvvars=",
	"-c", "core.sshCommand=ssh -oBatchMode=yes",
	"-c", "core.askPass=",
	"-c", "protocol.allow=user",
	"-c", "protocol.ext.allow=never",
	"-c", "protocol.git.allow=never",
	"-c", "help.autoCorrect=0",
	"-c", "core.alternateRefsCommand=true",
	"-c", "maintenance.auto=false",
	"-c", "fetch.recurseSubmodules=false",
	"-c", "fetch.bundleURI=",
	"-c", "diff.external=",
}

// noFetch stops git fetching a partial clone's missing objects. git before 2.39.4 (macOS 13's) ignores
// the first variable. The second allows only the transport "!", which nothing can provide: an empty
// list would allow the URL "::x", whose helper "remote-" an alias can answer.
var noFetch = []string{"GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=!"}

// fetchLocal limits a fetch to bundles and local repositories.
const fetchLocal = "GIT_ALLOW_PROTOCOL=file"

// driverOverrides returns overrides neutralizing every filter, diff
// textconv/command and merge driver command, every Git LFS extension and
// transfer command and every hook configured in the repo args touch (filters
// run on status/add, textconv on diff, merge drivers on merge). core.hooksPath
// covers hook files only: git also runs hook.<name>.command, on status
// (post-index-change) and on any ref update.
// git fetches a partial clone's missing objects on any read. gitCmd allows that
// only to fetch, whose bundle can hold deltas against them. It runs
// remote.<name>.uploadpack for a local URL; the repo's value wins over -c, so
// that remote gets the refused helper ext. It also runs the helper
// that remote.<name>.vcs or the URL names, or without an installed one the
// alias remote-<helper>, so aliases are cleared. Over HTTP it writes the
// server's cookies over http.cookieFile, which may be a shell startup file, so
// a repo that names one gets no saved cookies. It sends the user's ~/.netrc
// login for a host to the proxy or address the repo names, so such a repo gets
// fetchLocal. A fetch from a private promisor remote needs the user's own
// credential helper and core.sshCommand. The helper stays off for a repo that
// changes how git checks the server's certificate, sends a header (one that
// replaces the login makes the server refuse it and git erase it) or sets a
// credential or trace2 key: git takes a helper from it, or Git Credential
// Manager the file for its log or the directory for logins.
// Names come from the repo's config --list under the static prefix
// (which executes nothing). Git takes any name without a newline or NUL, so
// none is skipped. A name containing "=" (filter.a=b.clean,
// attribute filter=a=b) cannot ride -c, which git splits at the first "="
// ("-c filter.a=b.clean=cat" sets filter.a), so it goes to envPins:
// GIT_CONFIG_KEY_n=/GIT_CONFIG_VALUE_n= plus GIT_CONFIG_COUNT, whose values
// are not split (as scripts/sortie-git-safe.sh). git before 2.31 ignores
// them, so it is refused for such a repo. A failed listing is an
// error: git without the pins would run the repo's drivers (a config padded
// past the listing's output cap still parses for git).
func driverOverrides(ctx context.Context, args []string) (overrides []string, envPins []string, err error) {
	cfgArgs := append(append([]string{}, safeGitConfig...), configListArgs(args)...)
	// Only local and worktree scope (and their includes) are neutralized,
	// so a global/system filter such as filter.lfs.* keeps working. -z
	// frames entries as scope\0key\nvalue\0: the plain format lets a value
	// containing "\nlocal\tfilter.x.clean=..." forge a local driver line,
	// and truncates a key at its first "=" (a subsection may contain "=").
	scopedArgs := append(append([]string{}, cfgArgs...), "--show-scope", "-z")
	out, err := runGit(ctx, scopedArgs)
	if err != nil {
		return nil, nil, fmt.Errorf("list repo config drivers: %w", err)
	}
	seen := map[string]bool{}
	rerouted := false
	userSSH := ""
	addKey := func(key, val string) {
		if seen[key] {
			return
		}
		seen[key] = true
		if strings.Contains(key, "=") {
			n := len(envPins) / 2
			envPins = append(envPins,
				fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", n, key),
				fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", n, val))
			return
		}
		overrides = append(overrides, "-c", key+"="+val)
	}
	add := func(family, name, suffix, val string) {
		// The key keeps the subsection's exact (case-sensitive) spelling;
		// family/suffix are lowercased only to dedup.
		addKey(strings.ToLower(family)+"."+name+"."+suffix, val)
	}
	// pinLFS pins the keys that the user's installed Git LFS acts on: it runs
	// lfs.extension.<name>.clean and smudge, passes
	// lfs.customtransfer.<name>.path and the unquoted args to a shell
	// (ignoring the case of "customtransfer"), and deletes the old files in
	// the tmp of lfs.storage.
	pinLFS := func(key string) {
		parts := strings.Split(key, ".")
		if len(parts) < 2 || !asciiFoldEq(parts[0], "LFS") {
			return
		}
		name, suffix := strings.Join(parts[1:len(parts)-1], "."), strings.ToLower(parts[len(parts)-1])
		switch {
		case len(parts) == 2:
			if suffix == "storage" {
				addKey("lfs.storage", "")
			}
		case suffix == "clean", suffix == "smudge":
			add("lfs", name, suffix, "cat")
		case suffix == "path":
			add("lfs", name, suffix, "false")
		case suffix == "args":
			add("lfs", name, suffix, "")
		}
	}
	// Fields alternate scope, key\nvalue; a valueless key has no "\n" (an
	// empty value keeps it). A trailing scope with no key field ends the walk.
	fields := strings.Split(out, "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		scope, keyField := fields[i], fields[i+1]
		// The key ends at the first newline.
		key, value, ok := strings.Cut(keyField, "\n")
		if !ok {
			// Valueless key: still a configured driver, so neutralize it.
			key = keyField
		}
		if scope != "local" && scope != "worktree" {
			if (scope == "system" || scope == "global") && asciiFoldEq(key, "CORE.SSHCOMMAND") {
				userSSH = value
			}
			continue
		}
		if asciiFoldEq(key, "CORE.ATTRIBUTESFILE") {
			addKey(key, os.DevNull)
			continue
		}
		pinLFS(key)
		// Git LFS before 3.8.1 reads the plain key=value listing by line and
		// splits each line at its first "=", so a value or a subsection can
		// hold a key of its own.
		for line := range strings.SplitSeq(strings.Replace(keyField, "\n", "=", 1), "\n") {
			k, _, _ := strings.Cut(line, "=")
			pinLFS(k)
		}
		// Git lowercases section and variable but not the subsection
		// (driver name): -c filter.evildrv.clean does not neutralize
		// filter.EvilDrv.clean (verified against git config). So keep the
		// name's spelling and fold only family/suffix, ASCII-only (Turkish İ
		// never matches). The name is everything between the first and last
		// dot, covering dotted drivers (filter.a.b.clean is driver "a.b",
		// attribute filter=a.b).
		parts := strings.Split(key, ".")
		if asciiFoldEq(parts[0], "ALIAS") {
			addKey(key, "") // alias.<name> or alias.<name>.command
			continue
		}
		if asciiFoldEq(parts[0], "HTTP") { // http.<key> or http.<url>.<key>
			switch last := strings.ToLower(parts[len(parts)-1]); last {
			case "cookiefile", "savecookies":
				addKey(key[:len(key)-len(last)]+"savecookies", "false")
			case "proxy", "curloptresolve":
				rerouted = rerouted || value != ""
			case "sslverify", "sslcainfo", "sslcapath", "extraheader":
				addKey("credential.helper", "")
			}
			continue
		}
		if asciiFoldEq(parts[0], "TRACE2") { // git ignores a repo's, the manager does not
			addKey("credential.helper", "")
			continue
		}
		if asciiFoldEq(parts[0], "CREDENTIAL") { // credential.<key> or credential.<url>.<key>
			switch strings.ToLower(parts[len(parts)-1]) {
			case "username", "usehttppath": // only choose the login to ask for
			default:
				addKey("credential.helper", "")
			}
			continue
		}
		if len(parts) < 3 {
			continue
		}
		family, name, suffix := parts[0], strings.Join(parts[1:len(parts)-1], "."), strings.ToLower(parts[len(parts)-1])
		// `git config --list` already lowercases the suffix; ToLower only
		// affects crafted listings and cannot invent a non-ASCII match.
		isFamily := func(want string) bool { return asciiFoldEq(family, want) }
		switch {
		case isFamily("FILTER"):
			switch suffix {
			case "clean", "smudge":
				add(family, name, suffix, "cat")
			case "process":
				// What git lfs install --local writes. git prefers it to clean and smudge, and
				// pinned it fails status: the filter is required.
				if value != "git-lfs filter-process" && value != "git-lfs filter-process --skip" {
					add(family, name, suffix, "")
				}
			}
		case isFamily("DIFF"):
			switch suffix {
			case "textconv":
				add(family, name, suffix, "cat")
			case "command":
				add(family, name, suffix, "")
			}
		case isFamily("MERGE"):
			if suffix == "driver" {
				add(family, name, suffix, "")
			}
		case isFamily("HOOK"):
			if suffix == "command" {
				add(family, name, "enabled", "false")
			}
		case isFamily("REMOTE"):
			switch suffix {
			case "uploadpack":
				add(family, name, "vcs", "ext")
			case "proxy":
				rerouted = rerouted || value != ""
			case "vcs":
				// git runs git-remote-<value>: a path is a file of the checkout, a bare
				// name an installed helper.
				if strings.ContainsAny(value, `/\`) {
					add(family, name, suffix, "")
				}
			}
		}
	}
	if len(envPins) > 0 {
		out, err := runGit(ctx, []string{"version"})
		if err != nil {
			return nil, nil, fmt.Errorf("git version: %w", err)
		}
		var major, minor int
		if _, err := fmt.Sscanf(out, "git version %d.%d", &major, &minor); err != nil || major < 2 || major == 2 && minor < 31 {
			return nil, nil, errors.New(`the repo's config names a command in a section with "=", which only git 2.31 or later can turn off: remove it from .git/config or update git`)
		}
		envPins = append(envPins, fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(envPins)/2))
	}
	if rerouted {
		envPins = append(envPins, fetchLocal)
	}
	if userSSH != "" {
		overrides = append(overrides, "-c", "core.sshCommand="+userSSH+" -oBatchMode=yes")
	}
	return overrides, envPins, nil
}

// configListArgs targets the driver listing at the -C dirs before the
// subcommand, in order (git applies each relative to the last), else the
// working directory (git resolves the repo, including GIT_DIR). A -C after
// the subcommand belongs to it (diff -C is copy detection).
func configListArgs(args []string) []string {
	var out []string
	for i := 0; i < len(args) && strings.HasPrefix(args[i], "-"); i++ {
		switch args[i] {
		case "-C":
			if i+1 < len(args) {
				out = append(out, "-C", args[i+1])
			}
			i++
		case "-c":
			i++
		}
	}
	return append(out, "config", "--list")
}

// runGit runs git with argv (already safe-prefixed) and returns stdout capped
// like GitCtx's; used only for the driver listing.
func runGit(ctx context.Context, argv []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	var out, errb bytes.Buffer
	outW := textbound.NewBoundedWriter(&out, maxGitOutputBytes)
	errW := textbound.NewBoundedWriter(&errb, textbound.ErrorSnippetBytes)
	c := execctx.Command(ctx, "git", argv...)
	c.Stdout, c.Stderr = outW, errW
	c.Env = sanitizedGitEnv()
	if err := c.Run(); err != nil {
		return "", err
	}
	if oerr := outW.Err(); oerr != nil {
		return "", oerr
	}
	return out.String(), nil
}

// GitCtx runs the git CLI (no git API exists without vendoring one),
// bounded by ctx and gitTimeout. It strips only the trailing LF or CRLF: a
// repo path or branch may start or end with an ASCII or Unicode space
// (" café", branch "\u00a0lead"), which strings.TrimSpace would rename.
func GitCtx(ctx context.Context, args ...string) (string, error) {
	return gitCmd(ctx, gitTimeout, nil, args...)
}

// GitLimitCtx is GitCtx with its own limit, for calls whose work grows with the repo (fetch).
func GitLimitCtx(ctx context.Context, limit time.Duration, args ...string) (string, error) {
	return gitCmd(ctx, limit, nil, args...)
}

// GitStdinCtx is GitCtx with stdin from r, for git's --stdin batch modes
// (update-ref, cat-file --batch-check): one process answers every item
// instead of one process per item.
func GitStdinCtx(ctx context.Context, r io.Reader, args ...string) (string, error) {
	return gitCmd(ctx, gitTimeout, r, args...)
}

func gitCmd(ctx context.Context, limit time.Duration, stdin io.Reader, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var out, errb bytes.Buffer
	// stdout gets the full budget (callers parse it); stderr only a
	// display snippet, capped separately.
	outW := textbound.NewBoundedWriter(&out, maxGitOutputBytes)
	errW := textbound.NewBoundedWriter(&errb, textbound.ErrorSnippetBytes)
	// Driver-free subcommands skip driverOverrides' extra `git config
	// --list` process (three of a launch's CheckCtx calls are driver-free).
	sub := gitSubcommand(args)
	pins := safeGitConfig
	var overrides, envPins []string
	if !driverFreeSubcommand(sub) {
		pins = repoPins
		var err error
		if overrides, envPins, err = driverOverrides(ctx, args); err != nil {
			return "", fmt.Errorf("git %s: %w", textbound.SingleLine(sub), err)
		}
	}
	if sub != "fetch" { // the others need only what every partial clone has
		envPins = append(envPins, noFetch...)
	}
	c := execctx.Command(ctx, "git", append(append(append([]string{}, pins...), overrides...), args...)...)
	c.Stdin, c.Stdout, c.Stderr = stdin, outW, errW
	// git runs in a process group of its own, which stops when it reads an answer from the terminal.
	c.Env = append(append(sanitizedGitEnv(), envPins...), "GIT_TERMINAL_PROMPT=0")
	// Never echo argv ("-C <repo>", refspecs): the repo path names the user
	// (as in ls/doctor, no free-form values in shareable errors). Show only
	// the subcommand; the stderr snippet has $HOME redacted.
	label := textbound.SingleLine(sub)
	if err := c.Run(); err != nil {
		if oerr := outW.Err(); oerr != nil {
			return "", fmt.Errorf("git %s: %w: %s", label, oerr, textbound.RedactHome(textbound.Snippet(errb.String())))
		}
		return "", fmt.Errorf("git %s: %w: %s", label, err, textbound.RedactHome(textbound.Snippet(errb.String())))
	}
	if oerr := outW.Err(); oerr != nil {
		return "", fmt.Errorf("git %s: %w", label, oerr)
	}
	return strings.TrimSuffix(strings.TrimSuffix(out.String(), "\n"), "\r"), nil
}

// maxConfigValueBytes caps one config value configRead buffers: a remote URL
// is a few hundred bytes, and .git/config is repo-controlled (a restored or
// moved clone), so a planted value must not allocate without limit.
const maxConfigValueBytes = 64 << 10

// configRead runs `git -C dir args`, which must only read config, and returns
// the trimmed output, with the static safe-config pins (a config read runs no
// drivers), sanitized env, its own output cap and a 10s deadline instead of
// gitTimeout.
func configRead(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	label := "git " + strings.Join(args, " ") + " in " + textbound.DisplayPath(dir)
	cmd := execctx.Command(ctx, "git", append(append([]string{"-C", dir}, safeGitConfig...), args...)...)
	cmd.Env = sanitizedGitEnv()
	// Not cmd.Output: it would buffer an unbounded value before the deadline.
	var out bytes.Buffer
	outW := textbound.NewBoundedWriter(&out, maxConfigValueBytes)
	cmd.Stdout = outW
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s: %w", label, err)
	}
	if err := outW.Err(); err != nil {
		return "", fmt.Errorf("%s: output exceeds %d bytes: %w", label, maxConfigValueBytes, err)
	}
	return strings.TrimSpace(out.String()), nil
}

// gitSubcommand returns the first non-flag arg, skipping "-C <dir>" /
// "-c <k=v>" pairs whose values are paths or config. "" if none.
func gitSubcommand(args []string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-C" || a == "-c" {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		return a
	}
	return ""
}

// driverFreeSubcommand reports whether sub runs no repo-configured filter,
// textconv, merge driver or hook (rev-parse/rev-list resolve refs and ids, config
// reads settings, remote/for-each-ref list refs, cat-file reads objects by
// hash, and gitCmd forbids lazy fetches), so it needs no driverOverrides. Deliberately narrow: only
// subcommands callers run on driver-free paths. Anything else (status, diff,
// add, log, checkout, unknown) pays the listing.
func driverFreeSubcommand(sub string) bool {
	switch sub {
	case "rev-parse", "rev-list", "config", "remote", "for-each-ref", "cat-file":
		return true
	}
	return false
}

// TopCtx finds the working directory's repo root within ctx.
func TopCtx(ctx context.Context) (string, error) { return GitCtx(ctx, "rev-parse", "--show-toplevel") }

// githubRemote matches a URL (optional user info and port) or the scp-like
// form. The host is case-insensitive, and ssh.github.com is GitHub's SSH over
// port 443. User info stops at any character that could end the host part.
var githubRemote = regexp.MustCompile(`^(?:(?:https|ssh)://(?:[^/?#@\\\s]+@)?(?i:(?:ssh\.)?github\.com)(?::[0-9]+)?/|(?:[^/:?#@\\\s]+@)?(?i:github\.com)[:/])([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+?)(?:\.git)?/?$`)

// ParseGitHubRemote returns owner/name for a github.com remote URL.
func ParseGitHubRemote(url string) (string, bool) {
	m := githubRemote.FindStringSubmatch(url)
	if m == nil {
		return "", false
	}
	// Refuse "." / ".." components, as session.validate does (traversal in
	// later path/URL interpolation), so Check never yields a repo that
	// cannot persist. The regex alone accepts "maci0/..git" as name ".".
	owner, name, _ := strings.Cut(m[1], "/")
	if owner == "." || owner == ".." || name == "." || name == ".." {
		return "", false
	}
	return m[1], true
}

// RepoOfDir returns owner/name of dir's GitHub origin remote, else "": the
// identity of a checkout found by path (session's restore fallback). It asks
// for the fetch URL as CheckCtx does, which applies insteadOf and takes the
// first of several. Neither read fires hooks or filters.
func RepoOfDir(dir string) string {
	for _, args := range [][]string{{"remote", "get-url", "origin"}, {"config", "--get", "remote.origin.pushurl"}} {
		out, err := configRead(dir, args...)
		if err != nil || out == "" {
			continue
		}
		if repo, ok := ParseGitHubRemote(out); ok {
			return repo
		}
	}
	return ""
}

// ValidBranch reports whether name is safe as a git branch argv word.
func ValidBranch(name string) bool {
	if name == "" || !utf8.ValidString(name) || strings.HasPrefix(name, "-") || strings.HasSuffix(name, ".") {
		return false
	}
	if strings.Contains(name, "..") || strings.Contains(name, "@{") || name == "@" {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || part[0] == '.' || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	// textbound.HasControl refuses C1 controls and invisible format runes
	// (variation selectors pass: emoji branches carry U+FE0F); invalid UTF-8,
	// which session JSON cannot store, is refused above, so a branch Check
	// accepts can Save.
	if textbound.HasControl(name) {
		return false
	}
	for _, r := range name {
		if strings.ContainsRune(" ~^:?*[\\", r) {
			return false
		}
	}
	return true
}

// Info identifies the repo a run starts from.
type Info struct {
	Top    string // local root
	Branch string
	Repo   string // owner/name on GitHub
}

// detachedHead is `git status --porcelain=v2`'s branch.head value for a detached HEAD.
const detachedHead = "(detached)"

// status is what CheckCtx needs from one `git status --porcelain=v2 --branch`
// run: branch, commits ahead of upstream, and whether the worktree is dirty.
type status struct {
	branch      string
	upstream    string
	upstreamRef bool // branch.ab was reported: the upstream ref exists, so the ahead count is known
	ahead       int
	dirty       bool
}

// readStatus gets branch state and dirty flag in one git process instead of
// three more (rev-parse --abbrev-ref HEAD, rev-parse @{u}, rev-list
// @{u}..HEAD, each a process start plus ref resolution). Porcelain v2 always
// reports branch.ab (status.aheadBehind only affects the long format) except
// for a gone upstream ref, which rev-parse @{u} fails on.
func readStatus(ctx context.Context, top string) (status, error) {
	// Submodule work trees are not scanned: their own config drivers are not
	// in the listing driverOverrides pins. A moved submodule commit still shows.
	// Finding renames would read file contents that a partial clone can lack.
	out, err := GitCtx(ctx, "-C", top, "status", "--porcelain=v2", "--branch", "--no-renames", "--ignore-submodules=dirty")
	if err != nil {
		return status{}, err
	}
	return parseStatusListing(out)
}

// parseStatusListing reads one `git status --porcelain=v2 --branch` listing.
// Headers precede path entries; a listing that puts an entry first is walked
// fully. statusFull in the tests is the every-line reference it must equal.
func parseStatusListing(listing string) (status, error) {
	var st status
	for line := range strings.SplitSeq(listing, "\n") {
		switch {
		case line == "" || line[0] == '#':
			// Header lines: "# branch.<key> <value>".
			switch key, val, _ := strings.Cut(strings.TrimPrefix(line, "# branch."), " "); key {
			case "head":
				st.branch = val
			case "upstream":
				st.upstream = val
			case "ab":
				// "+N -M": commits ahead of and behind the upstream. Absent when
				// the upstream ref is gone: the ahead count is unknown, not zero.
				ahead, _, _ := strings.Cut(strings.TrimPrefix(val, "+"), " ")
				n, err := strconv.Atoi(ahead)
				if err != nil {
					// An unreadable count is not "up to date": that would pass a
					// branch the machine's clone is missing commits from.
					return status{}, fmt.Errorf("status branch.ab %q: %w", val, err)
				}
				st.ahead = n
				st.upstreamRef = true
			}
		default:
			st.dirty = true // a path entry ("1 ", "2 ", "u ", "? ", "! ")
			// Headers precede path entries, so once branch and upstream are
			// read the rest only repeats the dirty flag: a huge tree's listing
			// (tens of thousands of lines) stops at the first entry. Without
			// both headers the scan continues, so a differently ordered
			// listing still reads them.
			if st.upstreamRef && st.branch != "" {
				return st, nil
			}
		}
	}
	return st, nil
}

// CheckCtx, bounded by ctx, enforces what a remote run needs: a clean tree and
// a non-detached branch with no unpushed commits (the VM clones the remote
// branch, so local-only work would be missing), and a GitHub origin.
func CheckCtx(ctx context.Context) (Info, error) {
	var r Info
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	top, err := TopCtx(ctx)
	if err != nil {
		return r, fmt.Errorf("not in a git repo: %w", err)
	}
	r.Top = top
	st, err := readStatus(ctx, top)
	if err != nil {
		return r, err
	}
	if st.dirty {
		return r, errors.New("uncommitted changes: commit or stash them first (the VM clones the remote, so uncommitted work would not be there)")
	}
	if st.branch == detachedHead {
		return r, errors.New("detached HEAD: check out a branch first")
	}
	r.Branch = st.branch
	// The branch becomes an argv word on the machine (clone --branch,
	// checkout), where a leading '-' parses as a git option (--upload-pack=
	// runs commands): refuse before any session or remote command uses it.
	if !ValidBranch(r.Branch) {
		return r, fmt.Errorf("bad branch name %q", r.Branch)
	}
	if !st.upstreamRef {
		return r, fmt.Errorf("branch %s has no upstream; push it first", r.Branch)
	}
	// The machine clones origin's branch of this name, so another upstream proves nothing either way.
	ownUpstream := st.upstream == "origin/"+r.Branch
	if ownUpstream && st.ahead > 0 {
		return r, fmt.Errorf("branch %s has unpushed commits; the VM clones the remote, push first", r.Branch)
	}
	origin, err := GitCtx(ctx, "-C", top, "remote", "get-url", "origin")
	if err != nil {
		return r, fmt.Errorf("no origin remote: %w", err)
	}
	repo, ok := ParseGitHubRemote(origin)
	if !ok {
		return r, errors.New("origin is not a GitHub repo")
	}
	r.Repo = repo
	if !ownUpstream {
		n, err := GitCtx(ctx, "-C", top, "rev-list", "--count", "refs/remotes/origin/"+r.Branch+"..HEAD")
		if err != nil {
			return r, fmt.Errorf("branch %s is not known on origin; push it there first: %w", r.Branch, err)
		}
		if n != "0" {
			return r, fmt.Errorf("branch %s has commits origin lacks; the VM clones origin, push there first", r.Branch)
		}
	}
	return r, nil
}
