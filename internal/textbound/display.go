package textbound

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

type homeCache struct {
	raw   string
	nfc   string
	clean string
}

var cachedHome atomic.Pointer[homeCache]

func normalizedHome(home string) (nfc, clean string) {
	if c := cachedHome.Load(); c != nil && c.raw == home {
		return c.nfc, c.clean
	}
	if isASCII(home) {
		nfc = home
	} else {
		nfc = norm.NFC.String(home)
	}
	clean = filepath.Clean(nfc)
	cachedHome.Store(&homeCache{raw: home, nfc: nfc, clean: clean})
	return nfc, clean
}

// DisplayPath formats p for shareable output: collapses $HOME to ~/... using
// the platform separator, else keeps at most the last two path components.
func DisplayPath(p string) string {
	ascii := isASCII(p)
	if !ascii && !utf8.ValidString(p) {
		p = strings.ToValidUTF8(p, "\ufffd")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		// NFC both sides (macOS NFD $HOME vs NFC config); filepath.Rel handles
		// Windows separators, trailing slashes, and $HOME2 siblings.
		nh, _ := normalizedHome(home)
		np := p
		if !ascii {
			np = norm.NFC.String(p)
		}
		if rel, err := filepath.Rel(nh, np); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			if rel == "." {
				return "~"
			}
			return "~" + string(filepath.Separator) + SingleLine(rel)
		}
	}
	// Keep at most the trailing two cleaned components and strip controls.
	clean := filepath.Clean(p)
	sep := string(filepath.Separator)
	joined := clean
	if idx := strings.LastIndex(clean, sep); idx > 0 {
		if j := strings.LastIndex(clean[:idx], sep); j >= 0 {
			joined = clean[j+1:]
		}
	}
	return SingleLine(joined)
}

// RedactHome replaces $HOME prefixes in free text with ~/… (preserving non-home
// paths and skipping HOME=/).
func RedactHome(s string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return s
	}
	h, clean := normalizedHome(home)
	if filepath.Dir(clean) == clean {
		return s
	}
	ns := s
	if !isASCII(s) {
		ns = norm.NFC.String(s)
	}
	found := false
	// Check raw $HOME first (swallows padded separators), then filepath.Clean;
	// NFC matches NFD tool output on macOS, redactHomeOnce preserves $HOME2.
	if strings.Contains(ns, h) {
		ns, found = redactHomeOnce(ns, h), true
	}
	if clean != h && strings.Contains(ns, clean) {
		ns, found = redactHomeOnce(ns, clean), true
	}
	if !found {
		return s
	}
	return ns
}

// HomeDir returns os.UserHomeDir and rejects an empty path (which would make
// filepath.Join cwd-relative).
func HomeDir() (string, error) {
	home, err := os.UserHomeDir()
	if err == nil && home == "" {
		err = errors.New("home directory is empty")
	}
	return home, err
}

// SyncDir fsyncs dir so a create/rename/link inside it survives power loss,
// for every durable publish (session store, release cache, CLI logs, backend
// trust files). Callers wrap the error with their own context and surface
// it: a rejected directory sync must not pass as saved.
func SyncDir(dir string) error {
	d, err := openSyncDir(dir)
	if err != nil {
		return err
	}
	serr := syncDirHandle(d)
	cerr := d.Close()
	if serr != nil {
		return serr
	}
	return cerr
}

// MissingDirs lists the not-yet-existing chain at or above dir, deepest
// first. Snapshot it before os.MkdirAll so the caller can fsync the parent
// of every directory the create added: syncing only the innermost dir
// leaves its own entry (and each new ancestor's) one power loss from
// rolling back.
func MissingDirs(dir string) []string {
	var missing []string
	for d := filepath.Clean(dir); ; {
		if _, err := os.Stat(d); err == nil {
			break
		}
		missing = append(missing, d)
		parent := filepath.Dir(d)
		if parent == d {
			break
		}
		d = parent
	}
	return missing
}

// RedactFSErr strips the path-carrying layer from a filesystem error for
// shareable messages, keeping the errno text; ErrNotExist reads as "no such
// file". Shared by vm, session and cli so the rendering cannot drift.
func RedactFSErr(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("no such file")
	}
	return unwrapPathErr(err)
}

// endsPath reports whether rest, the text after a path, cannot continue its
// last component: it is empty or starts with a separator, a space or
// punctuation a message puts after a path (git quotes paths, errno text
// follows a colon).
func endsPath(rest string) bool {
	if rest == "" || rest == "." || strings.HasPrefix(rest, ". ") {
		return true
	}
	if b := rest[0]; b < utf8.RuneSelf {
		return b == filepath.Separator || isASCIISpace(b) || strings.ContainsRune("'\"`:;,)]}>", rune(b))
	}
	r, _ := utf8.DecodeRuneInString(rest)
	return r == filepath.Separator || unicode.IsSpace(r) || strings.ContainsRune("'\"`:;,)]}>", r)
}

// redactHomeOnce replaces every occurrence of h in s that ends there
// (endsPath) with ~, so a sibling ($HOME2) sharing h as a byte prefix keeps
// its name.
func redactHomeOnce(s, h string) string {
	sep := string(filepath.Separator)
	var b strings.Builder
	for {
		i := strings.Index(s, h)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		rest := s[i+len(h):]
		// h's own trailing separator is a boundary too: a padded $HOME
		// already ends the component.
		if padded := strings.HasSuffix(h, sep); padded || endsPath(rest) {
			b.WriteString(s[:i])
			b.WriteByte('~')
			// Exactly one separator, as DisplayPath renders it: a padded
			// $HOME concatenated with "/x" leaves "//", and a padded match
			// already ends with one.
			s = strings.TrimLeft(rest, sep)
			if s != "" && (padded || len(s) < len(rest)) {
				b.WriteString(sep)
			}
			continue
		}
		// Sibling prefix: keep the match untouched, search on.
		b.WriteString(s[:i+len(h)])
		s = rest
	}
}

// unwrapPathErr returns the Err of the outermost *PathError in err's chain
// (else *LinkError, else *SyscallError), dropping the raw path but keeping
// the errno text; otherwise err. Deeper wraps keep their types.
func unwrapPathErr(err error) error {
	var pe *os.PathError
	var le *os.LinkError
	var se *os.SyscallError
	switch {
	case errors.As(err, &pe):
		return pe.Err
	case errors.As(err, &le):
		return le.Err
	case errors.As(err, &se):
		return se.Err
	default:
		return err
	}
}
