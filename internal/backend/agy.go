package backend

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/maci0/sortie/internal/execctx"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

const (
	// maxAgySettingsBytes caps settings.json reads in trustAgyWorkspace,
	// which runs every launch: a runaway/corrupt file is not buffered whole.
	maxAgySettingsBytes = 1 << 20
	// maxTrustedWorkspaces caps trustedWorkspaces, which trustAgyWorkspace
	// grows by one entry per session dir and Release never shrinks. Past it
	// a new trust fails instead of growing the file without bound.
	maxTrustedWorkspaces = 1024
	// maxAgyLogBytes caps the agy log tail Status reads on every ls/status
	// poll: the log grows for the agent's whole life, and the two refusal
	// markers Status searches for are written near its end. A marker
	// scrolled past the window reports as plain Running (harmless).
	maxAgyLogBytes = 1 << 20
	// tmuxTimeout bounds one local tmux call; without it a hung tmux blocks status/ls forever.
	tmuxTimeout = 10 * time.Second
	// agyWaitS is 9 minutes, the longest verified single sleep on Antigravity.
	agyWaitS = 540
	agyModel = "gemini-4-neon-low"
	// maxTmuxOutputBytes caps one tmux call's discarded output, so a runaway
	// tmux fails the call instead of growing memory.
	maxTmuxOutputBytes = 1 << 20
	// tmuxWaitDelay bounds Run's pipe wait after the tmux client exits or
	// ctx cancels, so a helper inheriting the pipes cannot hold status/ls
	// past tmuxTimeout. Same bound as execctx.
	tmuxWaitDelay = 5 * time.Second
)

type agy struct{}

func init() {
	Register("agy", func(map[string]string) (Backend, error) { return agy{}, nil })
}

func (agy) Cloud() bool { return true }

// Workdir: Antigravity environments start without the repo; setup clones it here.
func (agy) Workdir() string { return remote.SessionDir + "/{repo}" }

func (a agy) Provision(ctx context.Context, s *session.Session, env Env) error {
	s.TmuxDir = cmp.Or(s.TmuxDir, tmuxDir()) // provisionCloud saves it before the launch
	err := provisionCloud(ctx, a, s, env, agyWaitS, a.launch)
	// WaitWith's two timeouts: AddressTimeout and the launch's own limit, which is shorter for a shell.
	if err != nil && (strings.Contains(err.Error(), "no tailcat address") || strings.Contains(err.Error(), "(address polls: ")) {
		// seen 2026-12-07: "I can't start an SSH server or reverse tunnel (such as tailcat) to expose this VM"
		return fmt.Errorf("%w; Antigravity's agent has declined to start the SSH server before, check its reply in agy /resume", err)
	}
	return err
}

func tmuxName(s *session.Session) string { return "sortie-" + s.ID }

// userCacheDir mirrors cli.cacheDir's platform fallback minus its XDG
// handling (sortieCacheDir does that): os.UserCacheDir, else cacheDir's
// HomeDir-based defaults (~/Library/Caches on darwin, absolute
// $LocalAppData on windows, else ~/.cache).
func userCacheDir() (string, error) {
	if v, err := os.UserCacheDir(); err == nil && v != "" {
		return v, nil
	}
	home, err := textbound.HomeDir()
	if err != nil {
		return "", err
	}
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Caches"), nil
	case "windows":
		if d := strings.Trim(os.Getenv("LocalAppData"), " \t\r\n"); d != "" && filepath.IsAbs(d) {
			return d, nil
		}
	}
	return filepath.Join(home, ".cache"), nil
}

// agyLog is the CLI log of a session's agy, where refusals show reliably
// (the TUI redraws over its error lines in the pane). The cache root
// mirrors cli.cacheDir's XDG_CACHE_HOME rule (ASCII-trimmed, blank is
// unset) and its refusals: a relative XDG_CACHE_HOME or missing home
// errors instead of routing the log to the temp dir, where status would
// read the wrong file and report Unknown for a refused agent.
func agyLog(s *session.Session) (string, error) {
	d, err := sortieCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "sortie", "agy", s.ID+".log"), nil
}

// sortieCacheDir is the cache root agyLog and the grok environment lock
// share: an absolute $XDG_CACHE_HOME, else the platform cache dir.
func sortieCacheDir() (string, error) {
	if v := strings.Trim(os.Getenv("XDG_CACHE_HOME"), " \t\r\n"); v != "" {
		if !filepath.IsAbs(v) {
			return "", fmt.Errorf("path in $XDG_CACHE_HOME is relative")
		}
		return v, nil
	}
	// Platform cache dir like cli.cacheDir, not a hardcoded ~/.cache: on
	// macOS/Windows that would split this log from every other cache file.
	return userCacheDir()
}

// prepareAgy does everything that can fail before an agent exists and returns its log path.
func prepareAgy(ctx context.Context, s *session.Session) (string, error) {
	for _, bin := range []string{"agy", "tmux"} {
		if _, err := exec.LookPath(bin); err != nil {
			return "", fmt.Errorf("%s not found: %w", bin, err)
		}
	}
	if err := trustAgyWorkspace(ctx, s.Dir); err != nil {
		return "", err
	}
	logPath, err := agyLog(s)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return "", err
	}
	return logPath, nil
}

// launch runs the agy TUI in a detached local tmux session: remote agents have no print or ACP mode
// ("--remote-agent does not support --print yet"), and tmux keeps the conversation open after we exit.
func (agy) launch(ctx context.Context, s *session.Session, prompt string) error {
	logPath, err := prepareAgy(ctx, s)
	if err != nil {
		return &ProvisionNotStarted{Err: err}
	}
	s.Agent = tmuxName(s)
	// Bounded like every tmux call: a hung tmux server must not pin launch.
	lctx, cancel := context.WithTimeout(ctx, tmuxTimeout)
	defer cancel()
	// argv form: tmux runs the command without a shell, so the prompt needs
	// no quoting. execctx.Command: on timeout the group kill reaps the tmux
	// client with any helper it spawned; WaitDelay (tmuxWaitDelay, which can
	// differ from execctx's) bounds Run's pipe wait past the deadline.
	c := tmuxCmd(lctx, s, "new-session", "-d", "-s", s.Agent, "--",
		"agy", "--remote-agent", "--model", agyModel, "--dangerously-skip-permissions",
		"--log-file", logPath, "-i", prompt)
	// The session starts in the client's directory. Not -c: tmux expands formats in it, so a "#S" in
	// a directory name would name another directory, and tmux starts in $HOME if that is missing.
	c.Dir = s.Dir
	c.Env = append(c.Env, "PWD="+s.Dir) // tmux keeps a symlinked path only from $PWD
	var out bytes.Buffer
	outW := textbound.NewBoundedWriter(&out, textbound.ErrorSnippetBytes)
	c.Stdout, c.Stderr = outW, outW
	if err := c.Run(); err != nil {
		// A rerun (ambiguous launch failure, double-launch) finds its own
		// session live and tmux refuses the duplicate name. That session
		// carries this run's prompt, so convergence is success: failing
		// would leak the first agent against the plan limit. Verified via
		// has-session (adoptLaunchedSession), not the error text.
		if adoptLaunchedSession(ctx, s) {
			return nil
		}
		err = withCtx(lctx, err)
		if oerr := outW.Err(); oerr != nil {
			err = errors.Join(err, oerr)
		}
		if out.Len() > 0 {
			// Snippet+RedactHome: raw tmux output can carry controls and
			// the $HOME-prefixed -c path into pasted bug reports.
			return fmt.Errorf("tmux: %w: %s", err, textbound.RedactHome(textbound.Snippet(out.String())))
		}
		return fmt.Errorf("tmux: %w", err)
	}
	if oerr := outW.Err(); oerr != nil {
		return fmt.Errorf("tmux: %w", oerr)
	}
	return nil
}

// adoptLaunchedSession reports whether tmux holds this launch's session
// after new-session failed. It retries has-session on fresh timeout
// contexts: against a cold tmux server new-session can fail yet create
// the session racily, and the launch ctx may already be spent. At most 3
// tries (tmuxTimeout each via tmux()); proven absence (exit 1) stops early.
func adoptLaunchedSession(ctx context.Context, s *session.Session) bool {
	for range 3 {
		actx, cancel := context.WithTimeout(ctx, tmuxTimeout)
		err := tmux(actx, s, "has-session", "-t", "="+s.Agent)
		cancel()
		if err == nil {
			return true
		}
		if tmuxAbsent(err) {
			return false
		}
	}
	return false
}

// trustAgyWorkspace adds dir to agy's trusted workspaces, so the CLI starts without a trust prompt.
func trustAgyWorkspace(ctx context.Context, dir string) error {
	home, herr := textbound.HomeDir()
	if herr != nil {
		return fmt.Errorf("agy settings: home directory: %w", herr)
	}
	path := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
	disp := textbound.DisplayPath(path) // shareable errors: never the raw $HOME path
	// Serialize the read-modify-write (trustlock.go): concurrent launches
	// otherwise lose each other's entry.
	lock, lerr := acquireTrustLock(ctx, path)
	if lerr != nil {
		return fmt.Errorf("agy settings %s: %w", disp, textbound.RedactFSErr(lerr))
	}
	defer lock.release()
	b, err := textbound.ReadCappedFile(path, maxAgySettingsBytes)
	if errors.Is(err, textbound.ErrFileTooLarge) {
		return fmt.Errorf("agy settings %s exceeds %d bytes; trim settings.json", disp, maxAgySettingsBytes)
	}
	if err != nil {
		return fmt.Errorf("agy settings %s: %w", disp, textbound.RedactFSErr(err))
	}
	// Re-marshalling decoded values would corrupt ones this launch does not
	// own (encoding/json turns invalid UTF-8 into U+FFFD, numbers go via
	// float64): keep raw json.RawMessage values, splice only the trusted
	// entry, and refuse non-UTF-8 files rather than rewrite them lossily.
	if !utf8.Valid(b) {
		return fmt.Errorf("agy settings %s: not valid UTF-8", disp)
	}
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(b, &settings); err != nil { // refuses data after the object too
		return fmt.Errorf("agy settings %s: %w", disp, textbound.RedactFSErr(err))
	}
	if settings == nil { // file holds JSON `null`: assignment below would panic
		settings = map[string]json.RawMessage{}
	}
	// A non-list trustedWorkspaces is corrupt config, refused: appending to
	// a nil list would discard every trust. One parse into []RawMessage
	// validates the shape and keeps each item's raw bytes for the splice.
	var elems []json.RawMessage
	if raw, present := settings["trustedWorkspaces"]; present && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &elems); err != nil {
			return fmt.Errorf("agy settings %s: trustedWorkspaces is not a list", disp)
		}
	}
	// JSON cannot store non-UTF-8 bytes: Marshal would turn a legal POSIX
	// path into U+FFFD and trust a directory that does not exist.
	if !utf8.ValidString(dir) {
		return fmt.Errorf("agy trusted workspace %s is not valid UTF-8; rename it to valid UTF-8", textbound.DisplayPath(dir))
	}
	cleanDir := norm.NFC.String(filepath.Clean(dir))
	for _, e := range elems {
		var s string
		if err := json.Unmarshal(e, &s); err == nil && norm.NFC.String(filepath.Clean(s)) == cleanDir {
			return nil
		}
	}
	if len(elems) >= maxTrustedWorkspaces {
		return fmt.Errorf("agy settings %s: trustedWorkspaces at cap %d; remove stale entries", disp, maxTrustedWorkspaces)
	}
	// Store the canonical form dedup compares on: an NFD or trailing-slash
	// entry need not byte-match the path agy opens. Existing items and
	// other keys keep their raw bytes (big integers, float spellings
	// survive); only cleanDir is marshalled fresh.
	enc, err := json.Marshal(cleanDir)
	if err != nil {
		return fmt.Errorf("agy settings %s: marshal: %w", disp, textbound.RedactFSErr(err))
	}
	elems = append(elems, enc)
	joined, err := json.Marshal(elems)
	if err != nil {
		return fmt.Errorf("agy settings %s: marshal: %w", disp, textbound.RedactFSErr(err))
	}
	// Normalize only array whitespace. Preserve item bytes.
	settings["trustedWorkspaces"] = joined
	out, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("agy settings %s: marshal: %w", disp, textbound.RedactFSErr(err))
	}
	// Write through a symlink (settings kept in a dotfiles directory): the rename below would
	// replace the link.
	if path, err = filepath.EvalSymlinks(path); err != nil {
		return fmt.Errorf("agy settings %s: %w", disp, textbound.RedactFSErr(err))
	}
	// Unique temp: a fixed suffix collides on double-launch. Under the trust
	// lock no live peer owns a temp, so sweep ones a killed launch stranded.
	textbound.PruneStaleTemps(filepath.Dir(path), ".settings-*.tmp", textbound.StaleTempMaxAge)
	f, err := os.CreateTemp(filepath.Dir(path), ".settings-*.tmp")
	if err != nil {
		return fmt.Errorf("agy settings %s: temp: %w", disp, textbound.RedactFSErr(err))
	}
	tmp := f.Name()
	defer os.Remove(tmp) // no-op after the rename succeeds
	if _, err := f.Write(out); err != nil {
		cerr := f.Close()
		return fmt.Errorf("agy settings %s: write: %w", disp, errors.Join(textbound.RedactFSErr(err), textbound.RedactFSErr(cerr)))
	}
	if err := f.Chmod(0o600); err != nil {
		cerr := f.Close()
		return fmt.Errorf("agy settings %s: chmod: %w", disp, errors.Join(textbound.RedactFSErr(err), textbound.RedactFSErr(cerr)))
	}
	// Sync before the rename (and the dir after) so power loss cannot leave
	// a truncated settings file.
	if err := f.Sync(); err != nil {
		cerr := f.Close()
		return fmt.Errorf("agy settings %s: sync: %w", disp, errors.Join(textbound.RedactFSErr(err), textbound.RedactFSErr(cerr)))
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("agy settings %s: close: %w", disp, textbound.RedactFSErr(err))
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("agy settings %s: rename: %w", disp, textbound.RedactFSErr(err))
	}
	if err := textbound.SyncDir(filepath.Dir(path)); err != nil {
		return fmt.Errorf("agy settings %s: sync dir: %w", disp, textbound.RedactFSErr(err))
	}
	return nil
}

// tmuxDir is the directory tmux keeps the default server's socket under: $TMUX_TMPDIR, or /tmp when that
// is unset or missing.
func tmuxDir() string {
	dir := os.Getenv("TMUX_TMPDIR")
	if _, err := os.Stat(dir); err == nil {
		if dir, err = filepath.Abs(dir); err == nil {
			return dir
		}
	}
	return "/tmp"
}

// tmuxCmd is a tmux call on the default server under s.TmuxDir, or under the caller's $TMUX_TMPDIR for a
// record without one. $TMUX would select the server of the pane sortie runs in, which a later call from
// another terminal does not ask.
func tmuxCmd(ctx context.Context, s *session.Session, args ...string) *exec.Cmd {
	c := execctx.Command(ctx, "tmux", args...)
	c.WaitDelay = tmuxWaitDelay
	c.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "TMUX=") })
	if s.TmuxDir != "" {
		c.Env = append(c.Env, "TMUX_TMPDIR="+s.TmuxDir)
	}
	return c
}

// tmux runs the local tmux CLI (it has no other interface), bounded by ctx
// and tmuxTimeout so a deadline-free ctx cannot hang status or ls on a stuck
// tmux. Output is discarded, capped at maxTmuxOutputBytes.
func tmux(ctx context.Context, s *session.Session, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, tmuxTimeout)
	defer cancel()
	c := tmuxCmd(ctx, s, args...)
	w := textbound.NewBoundedWriter(io.Discard, maxTmuxOutputBytes)
	c.Stdout = w
	if err := c.Run(); err != nil {
		err = withCtx(ctx, err)
		if werr := w.Err(); werr != nil {
			return errors.Join(err, werr)
		}
		return err
	}
	return w.Err()
}

// tmuxAbsent reports whether err is tmux's own "no such session" answer:
// has-session exits 1 for that and when no server runs. Any other failure
// (tmux missing, timeout) is not absence: treating it as Stopped (Status)
// or released (Release) would claim a live cloud agent is gone and leak it.
func tmuxAbsent(err error) bool {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return false
	}
	return ee.ExitCode() == 1
}

func (agy) Status(ctx context.Context, s *session.Session) Status {
	st, _ := (agy{}).StatusErr(ctx, s)
	return st
}

// StatusErr is Status with the cause on Unknown (tmux unreadable, log
// missing), so ls can name it instead of a bare "unknown".
func (agy) StatusErr(ctx context.Context, s *session.Session) (Status, error) {
	if err := tmux(ctx, s, "has-session", "-t", "="+tmuxName(s)); err != nil {
		if tmuxAbsent(err) {
			return Stopped, nil
		}
		return Unknown, fmt.Errorf("check tmux session %s: %w", tmuxName(s), err)
	}
	log, err := agyLogTail(s)
	switch {
	case err != nil:
		return Unknown, fmt.Errorf("read agy log for %s: %w", tmuxName(s), err)
	case bytes.Contains(log, []byte("RESOURCE_EXHAUSTED")):
		return Refused, nil // "Reached the limit of 15 running environments"
	case bytes.Contains(log, []byte("Failed to send message")):
		return Failed, nil
	}
	return Running, nil
}

// agyLogTail reads at most the last maxAgyLogBytes of s's agy log; seeking
// to the window requires a regular file.
func agyLogTail(s *session.Session) ([]byte, error) {
	logPath, err := agyLog(s)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(logPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if fi.Size() > maxAgyLogBytes {
		if !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("agy log is not a regular file")
		}
		if _, err := f.Seek(fi.Size()-maxAgyLogBytes, io.SeekStart); err != nil {
			return nil, err
		}
	}
	return io.ReadAll(io.LimitReader(f, maxAgyLogBytes))
}

// Release closes the local CLI. That does not end the remote turn: the
// agent ends it on seeing the release file rm writes, or by itself when
// nobody connected (orphanAfter).
//
// The agy log is removed only after the tmux session is gone: Status
// classifies Refused/Failed from it, so deleting it first would leave a
// failed release (broken tmux) as Unknown with the refusal record gone. A
// stale log from a failed release is harmless: Status checks has-session first.
func (agy) Release(ctx context.Context, s *session.Session) error {
	if err := tmux(ctx, s, "has-session", "-t", "="+tmuxName(s)); err != nil {
		if !tmuxAbsent(err) {
			return fmt.Errorf("check tmux session %s before release: %w", tmuxName(s), err)
		}
	} else if err := tmux(ctx, s, "kill-session", "-t", "="+tmuxName(s)); err != nil {
		return fmt.Errorf("kill tmux session %s: %w", tmuxName(s), err)
	}
	logPath, err := agyLog(s)
	if err != nil {
		return err
	}
	if err := os.Remove(logPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove agy log %s: %w", textbound.DisplayPath(logPath), textbound.RedactFSErr(err))
	}
	return nil
}
