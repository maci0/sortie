// Package session stores sortie sessions as JSON files, one per remote run.
package session

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"
	"golang.org/x/text/unicode/norm"

	"github.com/maci0/sortie/internal/gitrepo"
	"github.com/maci0/sortie/internal/ntfy"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/textbound"
)

// Session is one remote run, stored as one JSON file per ID in the store.
type Session struct {
	Name        string    `json:"name,omitempty"`
	Labels      []string  `json:"labels,omitempty"`
	ID          string    `json:"id"`
	Backend     string    `json:"backend"`
	Provider    string    `json:"provider,omitempty"`   // provider backend: sortie-provider-<name> suffix
	Agent       string    `json:"agent,omitempty"`      // grok: background composer id; agy: local tmux session; provider: VM handle
	TmuxDir     string    `json:"tmux_dir,omitempty"`   // agy: TMUX_TMPDIR of the tmux server that runs Agent; empty in older records
	Transport   string    `json:"transport,omitempty"`  // TransportTailcat or TransportSSH
	Addr        string    `json:"addr,omitempty"`       // tailcat address, or host:port for TransportSSH
	HostKey     string    `json:"host_key,omitempty"`   // provider only: pinned SSH host public key ("<type> <base64>") replacing known_hosts
	Topic       string    `json:"topic,omitempty"`      // cloud: rendezvous topic awaiting Addr; cleared once Addr is recorded
	Rendezvous  string    `json:"rendezvous,omitempty"` // cloud: "tailcat", "gitref", "tailnet", "boot", or "" for ntfy; how Addr reaches the launcher
	User        string    `json:"user,omitempty"`       // SSH user; empty means the local user name
	Branch      string    `json:"branch"`
	Base        string    `json:"base"`    // commit the run started from; pull bundles what came after it
	Repo        string    `json:"repo"`    // owner/name on GitHub
	Dir         string    `json:"dir"`     // local repo root
	Workdir     string    `json:"workdir"` // repo checkout on the VM
	Args        []string  `json:"args"`    // gauntlet flags as given
	NomadIP     string    `json:"nomad_ip,omitempty"`
	Profile     string    `json:"profile,omitempty"`      // launch profile (remote.Profiles); empty is gauntlet
	ScriptName  string    `json:"profile_name,omitempty"` // manifest's name for a custom script; ProfileName reports it
	Image       string    `json:"image,omitempty"`        // container image the profile runs in; empty: on the machine
	CachePaths  []string  `json:"cache_paths,omitempty"`
	Keep        bool      `json:"keep,omitempty"`
	DeployKeyID int64     `json:"deploy_key_id,omitempty"`
	Created     time.Time `json:"created"`
	// Versions at launch; empty in sessions from before they were recorded.
	SortieVersion     string `json:"sortie_version,omitempty"`
	GauntletVersion   string `json:"gauntlet_version,omitempty"`
	MicroagentVersion string `json:"microagent_version,omitempty"`
}

const (
	TransportTailcat = "tailcat"
	TransportSSH     = "ssh"
)

// Patterns for persisted session fields: later invocations interpolate ID,
// Addr, User, Workdir and Base into remote shell commands, local paths and
// dial calls, so a crafted file must not reach those sinks unchecked.
var tailcatAddrPattern = regexp.MustCompile(`^tc[A-Za-z0-9_-]{20,}$`)

// imagePattern is a container image reference as docker run takes it; a leading letter or digit keeps
// it from reading as a docker flag.
var imagePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@+-]{0,254}$`)

// providerNamePattern constrains external provider names so a session file can only name a
// sortie-provider-<name> binary on PATH, never a path, flag or arbitrary executable.
var providerNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// maxHostKeyLen bounds a pinned SSH host public key stored in a session file.
const maxHostKeyLen = 16 << 10

// maxSessionFileBytes caps one session record Load buffers and save()
// writes. Args, the only unbounded field, are argv-sized, so 1 MiB is
// generous while bounding List's per-file allocation against a planted
// oversized file.
const maxSessionFileBytes = 1 << 20

// hasLoneSurrogateEscape reports whether raw JSON bytes contain a \uXXXX
// escape in D800-DFFF not paired with a following low-surrogate escape.
// encoding/json decodes a lone surrogate to U+FFFD, silently corrupting
// the field; a valid pair decodes to its astral rune and is left alone.
func hasLoneSurrogateEscape(b []byte) bool {
	for i := 0; i+1 < len(b); i++ {
		if b[i] != '\\' {
			continue
		}
		if b[i+1] == '\\' {
			i++ // escaped backslash: following "ud800" is literal text
			continue
		}
		if b[i+1] != 'u' || i+5 >= len(b) {
			continue
		}
		v, err := strconv.ParseUint(string(b[i+2:i+6]), 16, 32)
		if err != nil || v < 0xd800 || v > 0xdfff {
			continue
		}
		if v >= 0xdc00 {
			return true // low surrogate with no preceding high
		}
		// High surrogate: valid only if immediately followed by \udc00-\udfff.
		j := i + 6
		if j+5 < len(b) && b[j] == '\\' && b[j+1] == 'u' {
			if w, err := strconv.ParseUint(string(b[j+2:j+6]), 16, 32); err == nil && w >= 0xdc00 && w <= 0xdfff {
				i = j + 5
				continue
			}
		}
		return true
	}
	return false
}

// hasDotDotComponent reports whether path has a ".." component between
// '/'s or at either end.
func hasDotDotComponent(path string) bool {
	for {
		i := strings.IndexByte(path, '/')
		if i < 0 {
			return path == ".."
		}
		if path[:i] == ".." {
			return true
		}
		path = path[i+1:]
	}
}

// validate checks every field a later command acts on. Empty fields stay
// allowed so minimal/legacy session files still load; a present field must
// be well-formed.
func (s *Session) validate() error {
	if s.Name != "" && !ValidName(s.Name) {
		return errors.New("invalid session name")
	}
	for _, l := range s.Labels {
		if !ValidLabel(l) {
			return errors.New("invalid label")
		}
	}
	if !ValidID(s.ID) {
		return fmt.Errorf("bad session id")
	}
	if !KnownBackend(s.Backend) {
		return fmt.Errorf("unknown backend")
	}
	// DeployKeyID is 0 when absent, else a positive GitHub id; readers test
	// != 0, so a negative id would read as present (ls KEY=yes, rm demands a
	// token) and name a key that cannot exist.
	if s.DeployKeyID < 0 {
		return fmt.Errorf("bad deploy key id")
	}
	if s.Profile != "" && (s.Profile == remote.ProfileGauntlet || !remote.KnownProfile(s.Profile)) {
		return errors.New("unknown profile")
	}
	if s.ScriptName != "" && (s.Profile != remote.ProfileCustom || !ValidName(s.ScriptName)) {
		return errors.New("bad profile name")
	}
	if !s.Gauntlet() && (s.Workdir != "" || s.DeployKeyID != 0) {
		return fmt.Errorf("%s session has checkout or deploy key metadata", s.Profile)
	}
	if s.Image != "" && !ValidImage(s.Image) {
		return errors.New("bad image")
	}
	switch s.Transport {
	case "", TransportTailcat, TransportSSH:
	default:
		return fmt.Errorf("unknown transport")
	}
	if !validTransportForBackend(s.Backend, s.Transport, s.Addr) {
		return fmt.Errorf("transport does not match backend for addr")
	}
	if s.Provider != "" {
		if s.Backend != providerBackend {
			return fmt.Errorf("provider set on non-provider backend")
		}
		if !ValidProviderName(s.Provider) {
			return fmt.Errorf("bad provider name")
		}
	}
	if s.TmuxDir != "" {
		if s.Backend != "agy" {
			return errors.New("tmux_dir on non-agy backend")
		}
		// tmux's own /tmp is not absolute to filepath on Windows.
		if !filepath.IsAbs(s.TmuxDir) && !strings.HasPrefix(s.TmuxDir, "/") {
			return errors.New("tmux_dir is not absolute")
		}
	}
	if s.HostKey != "" {
		// Only provider.Provision records a pin, from the plugin's report. Any other backend
		// has no writer, and dial prefers a pin over ~/.ssh/known_hosts: a crafted file
		// would skip the host-key check on an ssh server.
		if s.Backend != providerBackend {
			return fmt.Errorf("host_key on non-provider backend")
		}
		if s.Transport != TransportSSH {
			return fmt.Errorf("host_key requires ssh transport")
		}
		if !ValidHostKey(s.HostKey) {
			return fmt.Errorf("bad host key")
		}
	}
	for _, f := range []struct{ name, val string }{
		{"provider", s.Provider}, {"addr", s.Addr}, {"host_key", s.HostKey}, {"topic", s.Topic}, {"user", s.User}, {"agent", s.Agent}, {"branch", s.Branch},
		{"base", s.Base}, {"repo", s.Repo}, {"dir", s.Dir}, {"workdir", s.Workdir}, {"tmux_dir", s.TmuxDir},
	} {
		if textbound.HasControl(f.val) {
			return fmt.Errorf("%s contains control characters", f.name)
		}
	}
	if slices.ContainsFunc(s.Args, textbound.HasControl) {
		return errors.New("args contain control characters")
	}
	for _, v := range []string{s.SortieVersion, s.GauntletVersion, s.MicroagentVersion} {
		if !validVersion(v) {
			return errors.New("bad version")
		}
	}
	// Base is a git id: 7..64 hex (legacy files carry git's abbreviated
	// ids and must stay loadable).
	if s.Base != "" && !(len(s.Base) >= 7 && len(s.Base) <= 64 && textbound.IsHex(s.Base)) {
		return fmt.Errorf("bad base commit")
	}
	// Topic is the rendezvous secret the cloud prompt carries; a present value must
	// have NewTopicFrom's shape (shape only), or a crafted file routes the address
	// wait (and the prompt splice) at an attacker-chosen topic. A topic beside a
	// recorded Addr is stale (cleared when Addr lands) and ignored by
	// provisionCloud's rerun guard.
	if s.Topic != "" && !ntfy.ValidTopic(s.Topic) {
		return fmt.Errorf("bad topic")
	}
	switch s.Rendezvous {
	case "", "tailcat", "gitref", "tailnet", "boot":
	default:
		return fmt.Errorf("bad rendezvous")
	}
	if s.Repo != "" {
		owner, name, ok := strings.Cut(s.Repo, "/")
		if !ok || owner == "" || name == "" || strings.Contains(name, "/") ||
			owner == "." || owner == ".." || name == "." || name == ".." {
			return fmt.Errorf("bad repo")
		}
		for _, r := range s.Repo {
			if r != '/' && !('a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '.' || r == '_' || r == '-') {
				return fmt.Errorf("bad repo")
			}
		}
	}
	// gitrepo.ValidBranch is the one branch rule: a crafted file must not
	// smuggle a branch git refuses into the remote clone/checkout argv
	// (remote.Vars Branch -> setup.sh). Empty stays loadable for
	// minimal/legacy files, though ValidBranch would refuse it.
	if s.Branch != "" && !gitrepo.ValidBranch(s.Branch) {
		return fmt.Errorf("bad branch")
	}
	// A repo path may legally start with a space (see gitrepo.GitCtx), which
	// IsAbs would call relative; judge absoluteness past leading Unicode
	// spaces (NBSP/U+3000 padding from a pasted config included).
	if s.Dir != "" && !filepath.IsAbs(strings.TrimLeftFunc(s.Dir, unicode.IsSpace)) {
		return fmt.Errorf("dir is not absolute")
	}
	if s.Workdir != "" {
		if s.Workdir != "~" && !strings.HasPrefix(s.Workdir, "~/") && !strings.HasPrefix(s.Workdir, "/") {
			return fmt.Errorf("bad workdir")
		}
		if hasDotDotComponent(s.Workdir) {
			return fmt.Errorf("workdir has a .. component")
		}
		// setup.sh rm -rf's Workdir before publishing a fresh clone, so a
		// crafted "/", "~" or broad path must not load: pin it to the
		// exact shapes backend.Workdir provisions (grok: /workspace;
		// agy/ssh: ~/.sortie/<id>/<repo-name>). Empty stays loadable for
		// minimal legacy files that never reach setup.
		want := ""
		switch s.Backend {
		case "grok":
			want = "/workspace"
		case "agy", sshBackend, providerBackend:
			if s.Repo != "" {
				_, name, _ := strings.Cut(s.Repo, "/")
				want = "~/.sortie/" + s.ID + "/" + name
			}
		}
		if want == "" || s.Workdir != want {
			return fmt.Errorf("bad workdir")
		}
	}
	for _, f := range []struct{ name, val string }{{"user", s.User}, {"agent", s.Agent}} {
		// Variation selectors (U+FE00..U+FE0F, U+E0100..U+E01EF) are fine in
		// branches/dirs (emoji VS15/VS16, which textbound.HasControl allows)
		// but not in a login user or agent name. backend.parseHost refuses a
		// VS-bearing user, so reject at ingestion, or such a file loads and
		// fails cryptically at dial time.
		if strings.HasPrefix(f.val, "-") || strings.ContainsAny(f.val, " /@;") || strings.IndexFunc(f.val, unicode.IsSpace) >= 0 || textbound.HasVariationSelector(f.val) {
			return fmt.Errorf("bad %s", f.name)
		}
	}
	switch s.Transport {
	case TransportSSH:
		if s.Addr != "" {
			host, port, err := net.SplitHostPort(s.Addr)
			n, perr := strconv.Atoi(port)
			if err != nil || host == "" || perr != nil || n < 1 || n > 65535 {
				return fmt.Errorf("bad addr")
			}
			// Addr must round-trip parseHost's canonical form
			// (lowercase/punycode host, canonical port), or the file
			// dials/validates a different host than known_hosts recorded.
			if canon := canonicalSSHAddr(host, n); canon == "" || canon != s.Addr {
				return fmt.Errorf("bad addr")
			}
		}
	case TransportTailcat:
		if s.Addr != "" && !tailcatAddrPattern.MatchString(s.Addr) {
			return fmt.Errorf("bad addr")
		}
	}
	return nil
}

// canonicalSSHAddr returns host:port as parseHost stores it, or "" if host
// is not in that form: IP literals via net.IP.String, ASCII hosts already
// lowercase with no empty labels or leading dot, non-ASCII only as their
// punycode A-label (so raw Unicode never reaches known_hosts byte equality).
func canonicalSSHAddr(host string, port int) string {
	if ip := net.ParseIP(host); ip != nil {
		return net.JoinHostPort(ip.String(), strconv.Itoa(port))
	}
	if !utf8.ValidString(host) || host != strings.ToLower(host) || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || strings.Contains(host, "..") || host == "" || strings.HasPrefix(host, "-") {
		return ""
	}
	for _, r := range host {
		if r >= 0x80 {
			return ""
		}
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// NewID names a session by its start time in UTC with the full year, which
// also sorts sessions by age. UTC keeps IDs unique and ordered across DST (a
// fall-back hour repeats local wall times); the year keeps IDs a year apart
// distinct and ordered.
func NewID(t time.Time) string { return t.UTC().Format("20060102-150405") }

// storeDirErr renders a store-directory failure for shareable output:
// home-collapsed dir, redacted cause, a missing dir as "no such file"
// (List treats that as empty, so only a racing removal or a blocked parent
// reaches here).
func storeDirErr(dir string, err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("session store %s: no such file", textbound.DisplayPath(dir))
	}
	return fmt.Errorf("session store %s: %w", textbound.DisplayPath(dir), textbound.RedactFSErr(err))
}

// ValidID reports whether id has NewID's form or the legacy MMDD-HHMMSS form
// still found in stored sessions. IDs become file names and remote path
// fragments, so a traversal id (../evil, a/b) must never reach the
// filesystem; Remove of a missing well-formed id stays fine. validate and
// checkID (every store entry point) use it, so a file that saves always loads
// back. time.Parse rejects impossible dates (2026-02-31, Feb 29 in a non-leap
// year, month 13, hour 24); the year-less legacy layout keeps Feb 29 valid
// (year 0 parses as a leap year).
func ValidID(id string) bool {
	layout := "20060102-150405" // NewID
	switch len(id) {
	case 11: // legacy MMDD-HHMMSS (stored sessions, tests)
		layout = "0102-150405"
	case 15: // NewID YYYYMMDD-HHMMSS
	default:
		return false
	}
	_, err := time.Parse(layout, id)
	return err == nil
}

// Store holds one <id>.json per session.
type Store struct{ Dir string }

// DefaultStore is $XDG_STATE_HOME/sortie, else ~/.local/state/sortie. A
// relative XDG_STATE_HOME names no state dir (XDG spec), so DefaultStore
// keeps the home fallback (a test constructing a Store never inherits a
// poisoned env) and the CLI must surface the misconfiguration via
// StateDirErr, as cacheDir does for XDG_CACHE_HOME. With no home (HOME
// unset, no passwd entry) it uses the system temp dir, not a cwd-relative
// ".local/state/...", so the store stays put across cwd changes.
func DefaultStore() Store {
	if d := strings.Trim(os.Getenv("XDG_STATE_HOME"), " \t\r\n"); filepath.IsAbs(d) {
		return Store{filepath.Join(d, "sortie")}
	}
	home, err := textbound.HomeDir()
	if err != nil {
		return Store{filepath.Join(os.TempDir(), "sortie-state")}
	}
	return Store{filepath.Join(home, ".local", "state", "sortie")}
}

// StateDirErr reports a set-but-relative XDG_STATE_HOME (blank counts as
// unset): sessions would silently land in the home fallback, and `ls`/`rm`
// would act on the wrong store. It also reports a missing home with no
// absolute XDG_STATE_HOME: DefaultStore's TempDir fallback would let a
// launch succeed into a store a later command (HOME restored) reports as
// "no sessions". cacheDir fails the same way without XDG_CACHE_HOME or HOME.
func StateDirErr() error {
	d := strings.Trim(os.Getenv("XDG_STATE_HOME"), " \t\r\n")
	if d != "" && !filepath.IsAbs(d) {
		return fmt.Errorf("path in $XDG_STATE_HOME is relative (set an absolute path or unset it)")
	}
	if d == "" {
		if _, err := textbound.HomeDir(); err != nil {
			return fmt.Errorf("no home directory and no absolute $XDG_STATE_HOME (set HOME or XDG_STATE_HOME)")
		}
	}
	return nil
}

// KnownBackend reports whether this build loads sessions for backend name.
// backend imports session, so the list lives here and backend.Register panics on any
// other name, keeping the session file contract and the registry in one place. The
// slice is unexported so no caller can change it and desync the two checks.
func KnownBackend(name string) bool {
	return slices.Contains(knownBackends, name)
}

var knownBackends = []string{"agy", "grok", "provider", "ssh"}

// sshBackend and providerBackend reach their machines over plain TCP SSH;
// every other known backend is a cloud agent reaching its VM over tailcat.
// The Backend/Transport pairing is an invariant: Provision always sets both
// (ssh.go/provider.go TransportSSH, cloud.go TransportTailcat), and readers
// key off either half. Empty Transport stays loadable only with no Addr
// (legacy minimal files: nothing to dial yet).
const (
	sshBackend      = "ssh"
	providerBackend = "provider"
)

// validTransportForBackend reports whether transport is the transport
// backend provisions. Empty is accepted only when addr is empty (see above).
func validTransportForBackend(backend, transport, addr string) bool {
	if transport == "" {
		return addr == ""
	}
	if backend == sshBackend || backend == providerBackend {
		return transport == TransportSSH
	}
	return transport == TransportTailcat
}

func ValidName(s string) bool { return sessionName.MatchString(s) && !strings.HasPrefix(s, "bc-") }

var sessionName = regexp.MustCompile("^[a-zA-Z][a-zA-Z0-9_.-]{0,62}$")

func ValidLabel(s string) bool {
	k, v, ok := strings.Cut(s, "=")
	return ok && sessionName.MatchString(k) && v != "" && len(v) <= 256 && !textbound.HasControl(v) && utf8.ValidString(v)
}

// Named returns the session with this name, or nil. A corrupt session file is an error only when no
// readable session has the name.
func (st Store) Named(name string) (*Session, error) {
	all, err := st.List()
	var found *Session
	for _, s := range all {
		if s.Name == name {
			if found != nil {
				return nil, errors.New("ambiguous session name, use an ID")
			}
			found = s
		}
	}
	if found != nil {
		return found, nil
	}
	return nil, err
}

// ValidProviderName reports whether name is a valid sortie-provider-<name> suffix.
func ValidProviderName(name string) bool { return providerNamePattern.MatchString(name) }

// ValidHostKey reports whether line is a single canonical SSH public key ("<type> <base64>")
// with no comment, options, newlines or control characters.
func ValidHostKey(line string) bool {
	if line == "" || len(line) > maxHostKeyLen || textbound.HasControl(line) {
		return false
	}
	parts := strings.Split(line, " ")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return false
	}
	pub, comment, opts, rest, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil || comment != "" || len(opts) != 0 || len(bytes.TrimSpace(rest)) != 0 {
		return false
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))) == line
}

func (st Store) path(id string) string { return filepath.Join(st.Dir, id+".json") }

func syncDir(dir string) error {
	if err := textbound.SyncDir(dir); err != nil {
		return fmt.Errorf("session store %s: sync dir: %w", textbound.DisplayPath(dir), textbound.RedactFSErr(err))
	}
	return nil
}

// validUTF8 rejects a field value that is not valid UTF-8: encoding/json
// replaces invalid bytes with U+FFFD on marshal and unmarshal, silently
// corrupting a repo path with non-UTF-8 bytes (legal on POSIX).
func validUTF8(field, v string) error {
	if !utf8.ValidString(v) {
		return fmt.Errorf("session %s is not valid UTF-8: JSON cannot store non-UTF-8 bytes without corruption; rename the path to valid UTF-8", field)
	}
	return nil
}

// ErrExists reports a session file already present; SaveNew fails rather than clobbering it.
var ErrExists = errors.New("session already exists")

// checkID validates IDs for every store entry point (Save/SaveNew/Load/Remove/Exists).
func checkID(id string) error {
	if !ValidID(id) {
		return fmt.Errorf("invalid session id")
	}
	return nil
}

// normalizeCreated folds a persisted instant to UTC with no monotonic
// reading, so file content and comparisons do not depend on the host zone,
// a DST offset frozen at write time, or the writer's monotonic clock. Zero
// stays zero: legacy/minimal files may carry no instant, and callers (ls
// age) treat it as unknown rather than year 1.
func normalizeCreated(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.UTC().Round(0)
}

func (s *Session) validUTF8Fields() error {
	for _, f := range []struct{ name, v string }{
		{"id", s.ID}, {"backend", s.Backend}, {"provider", s.Provider}, {"agent", s.Agent}, {"transport", s.Transport},
		{"addr", s.Addr}, {"host_key", s.HostKey}, {"topic", s.Topic}, {"user", s.User}, {"branch", s.Branch}, {"base", s.Base},
		{"repo", s.Repo}, {"dir", s.Dir}, {"workdir", s.Workdir}, {"tmux_dir", s.TmuxDir},
	} {
		if err := validUTF8(f.name, f.v); err != nil {
			return err
		}
	}
	for _, f := range []struct {
		name string
		v    []string
	}{{"args", s.Args}, {"cache_paths", s.CachePaths}} {
		for i, v := range f.v {
			if err := validUTF8(f.name, v); err != nil {
				return fmt.Errorf("%w (%s[%d])", err, f.name, i)
			}
		}
	}
	return nil
}

// prepare checks that a loaded copy of s would equal s.
func (s *Session) prepare() error {
	s.Created = normalizeCreated(s.Created)
	if err := checkID(s.ID); err != nil {
		return err
	}
	if err := s.validate(); err != nil {
		return err
	}
	return s.validUTF8Fields()
}

// create makes the store directory if it is missing.
func (st Store) create() error {
	// Snapshot the missing chain before MkdirAll, which hides which levels
	// are new: each needs its entry fsynced in its parent before the ack, or
	// the first session can vanish on power loss despite the file+dir
	// fsyncs in write (see textbound.MissingDirs).
	created := textbound.MissingDirs(st.Dir)
	if err := os.MkdirAll(st.Dir, 0o700); err != nil {
		return storeDirErr(st.Dir, err)
	}
	// MkdirAll does not tighten a pre-existing wider state dir; do.
	if err := os.Chmod(st.Dir, 0o700); err != nil {
		return storeDirErr(st.Dir, err)
	}
	for _, d := range created {
		if err := syncDir(filepath.Dir(d)); err != nil {
			return err
		}
	}
	return nil
}

var errStoreBusy = errors.New("locked by another sortie process")

// storeLockWait bounds the wait for another writer, which holds the lock for a few fsyncs.
var storeLockWait = 30 * time.Second

// lock makes this process the store's only writer. Every write first reads the stored record or the
// other sessions' names, so a second writer in between would lose its change.
func (st Store) lock() (unlock func(), err error) {
	for deadline := time.Now().Add(storeLockWait); ; time.Sleep(10 * time.Millisecond) {
		unlock, err := tryLockStore(st.Dir)
		if errors.Is(err, errStoreBusy) && time.Now().Before(deadline) {
			continue
		}
		if err != nil {
			return nil, storeDirErr(st.Dir, err)
		}
		return unlock, nil
	}
}

// write installs s with publish(tmpName), from a unique temp in the store dir. The caller holds the
// lock and has prepared s.
func (st Store) write(s *Session, publish func(tmp string) error) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("session %s: marshal: %w", s.ID, err)
	}
	// Load refuses a record over maxSessionFileBytes as corrupt, so refuse
	// it here too, or oversized Args ack a session no command can load.
	if len(b) > maxSessionFileBytes {
		return fmt.Errorf("session %s exceeds %d bytes; shorten args", s.ID, maxSessionFileBytes)
	}
	// Sweep this ID's temps stranded by a killed save (its deferred Remove
	// never ran); List reads only .json, so they would otherwise stay forever.
	textbound.PruneStaleTemps(st.Dir, s.ID+".*.tmp", textbound.StaleTempMaxAge)
	tmp, err := os.CreateTemp(st.Dir, s.ID+".*.tmp")
	if err != nil {
		return fmt.Errorf("session %s temp in %s: %w", s.ID, textbound.DisplayPath(st.Dir), textbound.RedactFSErr(err))
	}
	defer os.Remove(tmp.Name()) // no-op after a successful publish
	if _, err := tmp.Write(b); err != nil {
		cerr := tmp.Close()
		return fmt.Errorf("session %s write: %w", s.ID, errors.Join(err, cerr))
	}
	if err := tmp.Chmod(0o600); err != nil {
		cerr := tmp.Close()
		return fmt.Errorf("session %s chmod: %w", s.ID, errors.Join(err, cerr))
	}
	// Flush before publishing: an acked session that power loss rolls back
	// to empty would be "corrupt", stranding its machine and deploy key. The
	// temp name is unique, so a failed sync leaves the previous file
	// untouched.
	if err := tmp.Sync(); err != nil {
		cerr := tmp.Close()
		return fmt.Errorf("session %s sync: %w", s.ID, errors.Join(err, cerr))
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("session %s close: %w", s.ID, err)
	}
	if err := publish(tmp.Name()); err != nil {
		return fmt.Errorf("session %s publish: %w", s.ID, textbound.RedactFSErr(err))
	}
	if err := syncDir(st.Dir); err != nil {
		return fmt.Errorf("session %s: %w", s.ID, err)
	}
	return nil
}

// corruptError marks one unreadable session file in List's joined error.
type corruptError struct{ error }

func (e corruptError) Unwrap() error { return e.error }

// update runs change, which writes s, under the store's lock.
func (st Store) update(s *Session, change func() error) error {
	if err := s.prepare(); err != nil {
		return err
	}
	if err := st.create(); err != nil {
		return err
	}
	unlock, err := st.lock()
	if err != nil {
		return err
	}
	defer unlock()
	return change()
}

// Save writes s atomically, so a crash never leaves a half-written session behind. Only Rename
// changes a stored name: a launch still saving its own copy must not undo one.
func (st Store) Save(s *Session) error {
	return st.update(s, func() error {
		if cur, err := st.Load(s.ID); err == nil {
			s.Name = cur.Name
		}
		return st.replace(s)
	})
}

func (st Store) replace(s *Session) error {
	return st.write(s, func(tmp string) error { return os.Rename(tmp, st.path(s.ID)) })
}

// SaveNew is Save that fails with ErrExists instead of overwriting. Two launches in the
// same second compute the same ID, and Exists+Save would let one overwrite the other,
// leaking a machine; the link is atomic, so exactly one racer installs its file. Later
// saves for a claimed session use Save.
func (st Store) SaveNew(s *Session) error {
	return st.update(s, func() error {
		if err := st.checkName(s.ID, s.Name); err != nil {
			return err
		}
		return st.write(s, func(tmp string) error {
			err := os.Link(tmp, st.path(s.ID))
			if errors.Is(err, os.ErrExist) {
				return ErrExists
			}
			return err
		})
	})
}

// checkName refuses a name that another readable session has. The caller holds the lock.
func (st Store) checkName(id, name string) error {
	if name == "" {
		return nil
	}
	existing, err := st.Named(name)
	if err != nil && !errors.As(err, new(corruptError)) {
		return err
	}
	if existing != nil && existing.ID != id {
		return errors.New("session name already in use")
	}
	return nil
}

func (st Store) Rename(id, name string) error {
	if !ValidName(name) {
		return errors.New("invalid session name")
	}
	if !st.Exists(id) {
		return NotFoundError{"no session " + id}
	}
	unlock, err := st.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if err := st.checkName(id, name); err != nil {
		return err
	}
	s, err := st.Load(id)
	if err != nil {
		return err
	}
	s.Name = name
	return st.replace(s)
}

// Remove deletes the session file; a missing file is not an error.
func (st Store) Remove(id string) error {
	if err := checkID(id); err != nil {
		return err
	}
	if _, err := os.Lstat(st.path(id)); errors.Is(err, os.ErrNotExist) {
		// Missing file or never-created store dir: nothing to lock, remove or
		// sync (and the dir must not be created here).
		return nil
	}
	unlock, err := st.lock()
	if err != nil {
		return err
	}
	defer unlock()
	err = os.Remove(st.path(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil // another process removed it since
	}
	if err != nil {
		return fmt.Errorf("session %s remove: %w", id, textbound.RedactFSErr(err))
	}
	// The removal must be durable.
	if err := syncDir(st.Dir); err != nil {
		return fmt.Errorf("session %s: %w", id, err)
	}
	return nil
}

// Exists checks for a stored session with this id.
func (st Store) Exists(id string) bool {
	if checkID(id) != nil {
		return false
	}
	_, err := os.Stat(st.path(id))
	return err == nil
}

// Load treats unknown keys, filename/ID mismatches, unknown backends or transports,
// and fields rejected by Session.validate as corrupt: acting on them would run a
// session this build cannot interpret. Add JSON keys with omitempty; never rename
// or remove existing keys. Older files still load (legacy_test.go). Older binaries
// reject unknown keys in newer files, so rollback must preserve access to newer
// sessions (docs/recovery.md). Legacy/minimal files may omit fields. A present
// Base must be a 7–64 digit hex Git ID and a present Dir must be absolute;
// prepare() supplies both via rev-parse HEAD and --show-toplevel.
func (st Store) Load(id string) (*Session, error) {
	if err := checkID(id); err != nil {
		return nil, err
	}
	// openSessionFile is the ownership chokepoint (fileguard_*.go). List and
	// Resolve funnel here, so ls/attach/logs/ssh/status/wait/pull/rm inherit
	// the refusal (List names it like any corrupt file).
	sf, err := openSessionFile(st.path(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, NotFoundError{"no session " + id}
	}
	if err != nil {
		return nil, fmt.Errorf("session %s is corrupt: %w", id, textbound.RedactFSErr(err))
	}
	// Bounded read: Load runs per file in List, so a planted oversized file
	// must not buffer whole; over the cap the file is corrupt. Size via the
	// open handle (fstat) so no swap after the check changes what is read.
	fi, serr := sf.Stat()
	if serr != nil {
		sf.Close()
		return nil, fmt.Errorf("session %s is corrupt: %w", id, textbound.RedactFSErr(serr))
	}
	if fi.Size() > maxSessionFileBytes {
		sf.Close()
		return nil, fmt.Errorf("session %s is corrupt: file exceeds %d bytes", id, maxSessionFileBytes)
	}
	b, err := io.ReadAll(io.LimitReader(sf, maxSessionFileBytes+1))
	cerr := sf.Close()
	if err == nil {
		err = cerr
	}
	if err != nil {
		return nil, fmt.Errorf("session %s: %w", id, textbound.RedactFSErr(err))
	}
	if int64(len(b)) > maxSessionFileBytes {
		return nil, fmt.Errorf("session %s is corrupt: file exceeds %d bytes", id, maxSessionFileBytes)
	}
	// encoding/json would replace invalid UTF-8 with U+FFFD, loading a
	// mangled dir/branch instead of rejecting the file (see validUTF8).
	if !utf8.Valid(b) {
		return nil, fmt.Errorf("session %s is corrupt: file is not valid UTF-8", id)
	}
	// Same lossy decode for lone-surrogate escapes (see hasLoneSurrogateEscape).
	if hasLoneSurrogateEscape(b) {
		return nil, fmt.Errorf("session %s is corrupt: lone surrogate escape", id)
	}
	var s Session
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("session %s is corrupt: %w", id, err)
	}
	if s.ID != id {
		return nil, fmt.Errorf("session %s is corrupt: stored id does not match", id)
	}
	// Exactly one JSON value per file: trailing data after the object is corrupt, not ignored.
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			err = errors.New("trailing data after session object")
		}
		return nil, fmt.Errorf("session %s is corrupt: %w", id, err)
	}
	if err := s.validate(); err != nil {
		return nil, fmt.Errorf("session %s is corrupt: %w", id, err)
	}
	// Fold a legacy local-time offset to UTC (see normalizeCreated).
	s.Created = normalizeCreated(s.Created)
	return &s, nil
}

// readStoreDir lists the store; tests swap it to remove a file between listing and loading.
var readStoreDir = os.ReadDir

// List returns all sessions, newest first. A corrupt file is skipped and
// named in the joined error, so it does not block the others (ls/Resolve/
// rm --all stay usable; deleting an explicit corrupt ID still goes through
// Load's strict path). The caller decides whether that is fatal (rm --all
// refuses to act blind); List fails outright only on store-level errors
// (unreadable directory). See docs/recovery.md "Corrupt session file".
func (st Store) List() ([]*Session, error) {
	ents, err := readStoreDir(st.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, storeDirErr(st.Dir, err)
	}
	var out []*Session
	var corrupt []error
	for _, e := range ents {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		s, err := st.Load(id)
		if err != nil {
			if errors.As(err, new(NotFoundError)) {
				continue // removed by another sortie process since ReadDir
			}
			if !ValidID(id) { // Load's refusal does not repeat an ID it cannot trust
				err = fmt.Errorf("%s: %w", textbound.DisplayPath(st.path(id)), err)
			}
			corrupt = append(corrupt, corruptError{err})
			continue
		}
		out = append(out, s)
	}
	// After compares instants regardless of zone, so legacy local-offset values order
	// correctly. Equal Created (same-second launches, legacy files) tie-breaks on ID:
	// ReadDir order is filesystem-dependent, and Resolve/ls must pick consistently.
	slices.SortFunc(out, func(a, b *Session) int {
		if a.Created.Equal(b.Created) {
			return strings.Compare(a.ID, b.ID)
		}
		if a.Created.After(b.Created) {
			return -1
		}
		return 1
	})
	return out, errors.Join(corrupt...)
}

// Resolve returns the session named id. Without an id it returns the newest session whose local repo is
// repoDir; outside a repo (repoDir empty) only a sole session is picked, so a command never acts on
// another repo's run by accident. Corrupt files do not block reaching a good session by repo
// (List skips them); an explicit id fails strict in Load. When nothing usable remains (all
// corrupt, or the store unreadable) Resolve says so: "no sessions" would send the operator to
// start a run while a live session's file sits unreadable beside its machine and deploy key
// (docs/recovery.md "Corrupt session file").
func (st Store) Resolve(id, repoDir string) (*Session, error) {
	if id != "" {
		return st.Load(id)
	}
	all, listErr := st.List()
	if len(all) == 0 && listErr != nil {
		return nil, fmt.Errorf("no usable session in %s: %w (fix or delete the named file, see docs/recovery.md)", textbound.DisplayPath(st.Dir), listErr)
	}
	if len(all) == 0 {
		return nil, NotFoundError{"no sessions; start one with: sortie run PROFILE"}
	}
	if repoDir == "" {
		if listErr != nil { // an unreadable file is a session too, so none is the only one
			return nil, fmt.Errorf("no repo to pick a session by; give an ID (sortie ls): %w", listErr)
		}
		if len(all) == 1 {
			return all[0], nil
		}
		return nil, fmt.Errorf("%d sessions and no repo to pick by; give an ID (sortie ls)", len(all))
	}
	// SameFile pass with repoDir stat'd once; samePath (which stats both
	// sides) below then covers gone paths, and the restore fallback reuses
	// this stat's answer.
	repoExists := false
	if fi, err := os.Stat(filepath.Clean(repoDir)); err == nil {
		repoExists = true
		for _, s := range all {
			if s.Dir == "" {
				continue
			}
			if si, err := os.Stat(filepath.Clean(s.Dir)); err == nil && os.SameFile(si, fi) {
				return s, nil
			}
		}
	}
	for _, s := range all {
		if s.Dir != "" && samePath(s.Dir, repoDir) {
			return s, nil
		}
	}
	// Restore fallback: a state dir restored from a backup (or a repo moved
	// by hand) records an absolute repo path that no longer exists. Repo
	// (owner/name) survives the move, and repoDir's repo is read from its
	// origin remote: when no session's Dir exists, the newest session of
	// that repo is the restored one. Never across repos (Repo is validated
	// at Save/Load), and only when every Dir is gone: a live different Dir
	// is a different repo, left to the operator by the error below. The
	// stat pass runs first because reading the remote costs two git
	// processes whose answer a live Dir makes unused.
	if repoExists && allDirsGone(all) {
		if repo := gitrepo.RepoOfDir(repoDir); repo != "" {
			var newest *Session
			for _, s := range all {
				if s.Repo == repo && (newest == nil || s.Created.After(newest.Created)) {
					newest = s
				}
			}
			if newest != nil {
				return newest, nil
			}
		}
	}
	return nil, NotFoundError{"no session for " + textbound.DisplayPath(repoDir) + "; give an ID (sortie ls)"}
}

// samePath compares two Clean directory paths. When both exist, os.SameFile
// decides, correct through symlinks and on case-insensitive (macOS default:
// "/Users/x/Repo" is "/Users/x/repo") and case-sensitive filesystems alike,
// with no GOOS branch. Otherwise (a moved/deleted repo) NFC equality
// decides: macOS presents names in NFD while git or config may carry NFC
// (or the reverse). A case-only difference never matches in the fallback:
// on a case-insensitive filesystem SameFile already decided, and on a
// case-sensitive one the spellings are distinct directories (probing a
// lowercase form could hit a third, unrelated one).
func samePath(a, b string) bool {
	ac, bc := filepath.Clean(a), filepath.Clean(b)
	if ai, err := os.Stat(ac); err == nil {
		if bi, err := os.Stat(bc); err == nil && os.SameFile(ai, bi) {
			return true
		}
	}
	return norm.NFC.String(ac) == norm.NFC.String(bc)
}

// allDirsGone reports whether no session records a Dir that still exists.
func allDirsGone(all []*Session) bool {
	for _, s := range all {
		if s.Dir == "" {
			continue
		}
		if _, err := os.Stat(filepath.Clean(s.Dir)); err == nil {
			return false
		}
	}
	return true
}

// maxVersionLen bounds a recorded version; release tags are far shorter.
const maxVersionLen = 64

// validVersion reports whether v is empty or a plain version string (a
// release tag, or "dev"), safe to print in ls.
func validVersion(v string) bool {
	if len(v) > maxVersionLen {
		return false
	}
	for _, r := range v {
		if !('a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '.' || r == '-' || r == '+' || r == '_') {
			return false
		}
	}
	return true
}

// Gauntlet reports whether the session runs gauntlet on a checkout of its repo: the default profile.
func (s *Session) Gauntlet() bool { return s.Profile == "" }

// ProfileName returns the launch profile for display: a custom script's name from its manifest, and
// gauntlet for the default.
func (s *Session) ProfileName() string {
	if s.Gauntlet() {
		return remote.ProfileGauntlet
	}
	return cmp.Or(s.ScriptName, s.Profile)
}

// Runs reports whether the profile uses remote tmux (all except shell).
func (s *Session) Runs() bool { return s.Profile != remote.ProfileShell }

// ValidImage reports whether ref is a container image reference a session may record.
func ValidImage(ref string) bool { return imagePattern.MatchString(ref) }

// NotFoundError is a lookup that matched no session: an unknown ID, an empty store, or a repo
// with none.
type NotFoundError struct{ Msg string }

func (e NotFoundError) Error() string { return e.Msg }
