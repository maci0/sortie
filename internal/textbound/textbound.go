// Package textbound limits untrusted display and error text. DisplayPath and
// RedactFSErr format local paths and filesystem errors for sharing without exposing
// usernames in $HOME. HomeDir resolves $HOME for all higher layers.
package textbound

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// TruncateBytes strips controls (stripControls), cuts b at <=maxBytes without
// splitting UTF-8 or grapheme clusters, and trims space. Invalid bytes become
// U+FFFD before cutting so output is always valid UTF-8 and terminal/log safe.
func TruncateBytes(b []byte, maxBytes int) string {
	maxBytes = max(maxBytes, 0)
	b = stripControls(b)
	return strings.TrimSpace(truncateBytes(b, maxBytes))
}

// Snippet trims s and replaces C0/C1 controls (except \t/\n), CR, bidi/format
// runes (matching dropRune), and invalid UTF-8 bytes with U+FFFD for untrusted
// terminal/log output. Callers that parse raw output (e.g. JSON) must not use it.
func Snippet(s string) string { return strings.TrimSpace(stripControlsString(s)) }

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func isCleanASCII(s string) bool {
	for i := range len(s) {
		c := s[i]
		if (c < 0x20 && c != '\t' && c != '\n') || c >= 0x7f {
			return false
		}
	}
	return true
}

func isASCIISpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\v' || b == '\f' || b == '\r'
}

// HasControl reports whether s contains a C0/C1 control or invisible format rune
// (isFormat excluding emoji variation selectors U+FE00..U+FE0F/U+E0100..U+E01EF).
// Shared gate for session fields, gitrepo branches, and vm TERM; callers refusing
// whitespace also check unicode.IsSpace.
func HasControl(s string) bool {
	for i := range len(s) {
		c := s[i]
		if c < 0x20 || c == 0x7f {
			return true
		}
		if c >= utf8.RuneSelf {
			for _, r := range s[i:] {
				if r < 0x20 || (r >= 0x7f && r <= 0x9f) || isFormat(r) && !isVariationSelector(r) {
					return true
				}
			}
			return false
		}
	}
	return false
}

// IsHex reports whether s is nonempty and all hex digits (shared by
// session.Base, 7..64 digits, and cmds' full 40/64-digit object ids).
func IsHex(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range []byte(s) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// stripControlsString is the string counterpart of stripControls but
// replaces (not drops) C0/C1 controls except tab/newline, CR, bidi/format
// runes and invalid UTF-8 bytes with U+FFFD, because Snippet callers
// split/parse the result by line.
func stripControlsString(s string) string {
	if isCleanASCII(s) {
		return s
	}
	if strings.IndexFunc(s, isControl) < 0 && utf8.ValidString(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		if r == utf8.RuneError && size == 1 {
			// Invalid byte (a genuine U+FFFD decodes as size 3).
			b.WriteRune(utf8.RuneError)
			s = s[1:]
			continue
		}
		if isControl(r) {
			b.WriteRune(utf8.RuneError)
		} else {
			b.WriteString(s[:size])
		}
		s = s[size:]
	}
	return b.String()
}

func isControl(r rune) bool {
	return (r < 0x20 && r != '\t' && r != '\n') || (r >= 0x7f && r <= 0x9f) || isFormat(r)
}

// SingleLine is Snippet with newlines collapsed to spaces to prevent log-line
// forging in wrapped errors and single-line displays.
func SingleLine(s string) string {
	// ReplaceAll returns s itself when no newline is present.
	return strings.ReplaceAll(Snippet(s), "\n", " ")
}

// TrimEnvToken trims surrounding Unicode whitespace and format runes from
// non-path env/flag tokens (backend names, GH tokens, TERM). Path envs use
// ASCII-only trim since leading NBSP is a valid path character.
func TrimEnvToken(s string) string {
	start := 0
	for start < len(s) && s[start] < utf8.RuneSelf && isASCIISpace(s[start]) {
		start++
	}
	end := len(s)
	for end > start && s[end-1] < utf8.RuneSelf && isASCIISpace(s[end-1]) {
		end--
	}
	s = s[start:end]
	if len(s) == 0 || (s[0] < utf8.RuneSelf && s[len(s)-1] < utf8.RuneSelf) {
		return s
	}
	return strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || isFormat(r) })
}

// isFormat reports invisible/spoofing runes shared by dropRune and isControl:
// Cf (bidi/zero-width/BOM/ZWJ/Arabic marks/shorthand/musical/tag chars),
// Other_Default_Ignorable_Code_Point (U+034F, Hangul fillers, Khmer aq/aa,
// reserved), U+180E, U+2028/U+2029 (line/paragraph breaks), and variation
// selectors (U+FE00..U+FE0F, U+E0100..U+E01EF, Mongolian U+180B..U+180D/U+180F,
// which IDNA silently drops). HasControl exempts only emoji variation selectors.
func isFormat(r rune) bool {
	return r == 0xad || r == 0x061c || r == 0x180e ||
		unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) ||
		(r >= 0x200b && r <= 0x200f) ||
		(r >= 0x2028 && r <= 0x2029) ||
		(r >= 0x202a && r <= 0x202e) || (r >= 0x2060 && r <= 0x206f) ||
		(r >= 0xfe00 && r <= 0xfe0f) ||
		r == 0xfeff || (r >= 0xe0100 && r <= 0xe01ef) ||
		(r >= 0xfff9 && r <= 0xfffb) ||
		(r >= 0x0600 && r <= 0x0605) || r == 0x06dd || r == 0x070f ||
		(r >= 0x0890 && r <= 0x0891) || r == 0x08e2 ||
		(r >= 0x180b && r <= 0x180d) || r == 0x180f ||
		(r >= 0x1bca0 && r <= 0x1bca3) || (r >= 0x1d173 && r <= 0x1d182) ||
		r == 0xe0001 || (r >= 0xe0020 && r <= 0xe007f)
}

// isGraphemeTailRune reports runes extending a preceding base (combining marks,
// Hangul Jamo vowels/finals, emoji skin-tone modifiers; ZWJ/variation selectors
// are already stripped). Known limit: Indic virama half-conjuncts (UAX #29 GB9c)
// await an authoritative Indic_Conjunct_Break=Linker table.
func isGraphemeTailRune(r rune) bool {
	return unicode.In(r, unicode.Mn, unicode.Me, unicode.Mc) ||
		(r >= 0x1160 && r <= 0x11ff) || (r >= 0x1f3fb && r <= 0x1f3ff)
}

func truncateBytes(b []byte, maxBytes int) string {
	if len(b) <= maxBytes {
		return string(b)
	}
	if maxBytes == 0 {
		return ""
	}
	if b[maxBytes-1] < utf8.RuneSelf && b[maxBytes] < utf8.RuneSelf {
		return string(b[:maxBytes])
	}
	// Cut at a rune boundary first: DecodeLastRune reports a mid-sequence
	// cut as RuneError,1 repeatedly until the incomplete tail is gone.
	cut := b[:maxBytes]
	for len(cut) > 0 {
		r, size := utf8.DecodeLastRune(cut)
		if r != utf8.RuneError || size != 1 {
			break
		}
		cut = cut[:len(cut)-1]
	}
	// Drop the final cluster if the first omitted rune extends it (e.g.
	// combining mark after base); invalid trailing bytes extend nothing.
	if len(cut) == 0 {
		return ""
	}
	if len(cut) < len(b) {
		next, _ := utf8.DecodeRune(b[len(cut):])
		if next != utf8.RuneError && extendsGrapheme(b[:len(cut)], next) {
			cut = dropLastGrapheme(cut)
		}
	}
	return string(cut)
}

// extendsGrapheme reports whether next, the first rune after a cut, would
// continue the cluster ending at prefix: a combining mark / Hangul jamo
// vowel or trailing consonant / emoji skin-tone modifier always extends
// its base; a regional indicator extends only an odd trailing run of
// them (the second flag half).
func extendsGrapheme(prefix []byte, next rune) bool {
	if isGraphemeTailRune(next) {
		return true
	}
	if next < 0x1f1e6 || next > 0x1f1ff {
		return false
	}
	n := 0
	for len(prefix) > 0 {
		r, size := utf8.DecodeLastRune(prefix)
		if r < 0x1f1e6 || r > 0x1f1ff {
			break
		}
		n++
		prefix = prefix[:len(prefix)-size]
	}
	return n%2 == 1
}

// dropLastGrapheme removes the final cluster from b: trailing grapheme-tail
// runes plus their base. For a flag it drops one regional indicator: it is
// reached only after extendsGrapheme saw an odd run, whose lone trailing
// half is the cluster.
func dropLastGrapheme(b []byte) []byte {
	for len(b) > 0 {
		r, size := utf8.DecodeLastRune(b)
		if r == utf8.RuneError && size == 1 {
			break
		}
		b = b[:len(b)-size]
		if !isGraphemeTailRune(r) {
			break
		}
	}
	return b
}

// drainCapBytes caps discarded HTTP body bytes for keep-alive reuse.
const drainCapBytes = 1 << 20

// readSnippet reads up to max bytes and drains up to drainCapBytes for
// connection reuse, returning read error else drain error.
func readSnippet(r io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, max))
	_, derr := io.Copy(io.Discard, io.LimitReader(r, drainCapBytes))
	if err != nil {
		return b, err
	}
	return b, derr
}

// DrainBody discards up to drainCapBytes from r so keep-alive connections
// return to the pool after capped reads or early exits.
func DrainBody(r io.Reader) {
	_, _ = io.Copy(io.Discard, io.LimitReader(r, drainCapBytes))
}

// statusSnippetMaxBytes bounds an HTTP status error's display body text.
const statusSnippetMaxBytes = 512

// StatusSnippet reads r's display snippet for an HTTP status error: the
// home-redacted statusSnippetMaxBytes head, plus the read error to join to
// the status. Shared by every status-error type (github.statusError,
// ntfy.pollStatusError, backend's grok RPC).
func StatusSnippet(r io.Reader) (string, error) {
	msg, err := readSnippet(r, statusSnippetMaxBytes)
	return RedactHome(TruncateBytes(msg, statusSnippetMaxBytes)), err
}

// ErrOverflow reports that a BoundedWriter reached its cap.
var ErrOverflow = errors.New("output exceeds size limit")

// ErrFileTooLarge reports that ReadCappedFile found more than its limit.
// The bytes read (limit+1) are still returned alongside it, so a caller
// probing only a header can treat the sentinel as "longer than the probe".
var ErrFileTooLarge = errors.New("file exceeds read cap")

// ReadCappedFile reads at most limit+1 bytes of path: a file larger than
// limit reports ErrFileTooLarge (with those bytes) instead of buffering
// whole.
func ReadCappedFile(path string, limit int) ([]byte, error) {
	if limit < 0 {
		return nil, fmt.Errorf("ReadCappedFile: negative limit %d", limit)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(b) > limit {
		return b, ErrFileTooLarge
	}
	return b, nil
}

// OnceWriter forwards writes to w and remembers the first write error or
// short write. Callers whose output must reach the operator (a streamed
// remote run) check Err afterwards, else a failed write reads as a clean run
// with truncated output. Safe for concurrent use: ssh copies stdout and
// stderr from separate goroutines.
type OnceWriter struct {
	mu  sync.Mutex
	w   io.Writer
	err error
}

// NewOnceWriter wraps w, recording the first error it returns.
func NewOnceWriter(w io.Writer) *OnceWriter { return &OnceWriter{w: w} }

// Err returns the first error a write hit, or nil.
func (w *OnceWriter) Err() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

func (w *OnceWriter) Write(p []byte) (int, error) {
	// The wrapped writer (a terminal, a bytes.Buffer) need not be safe for concurrent use.
	w.mu.Lock()
	n, err := w.w.Write(p)
	if w.err == nil {
		switch {
		case err != nil:
			w.err = err
		case n < len(p):
			w.err = io.ErrShortWrite
		}
	}
	w.mu.Unlock()
	return n, err
}

// ErrorSnippetBytes caps a stderr display snippet.
const ErrorSnippetBytes = 64 << 10

// Writer wraps an io.Writer with a shared hard byte cap; concurrency-safe
// (x/crypto/ssh copies stdout and stderr from separate goroutines).
type Writer struct {
	mu  sync.Mutex
	w   io.Writer
	rem int64
	err error
}

// Err returns the first Write error (ErrOverflow or inner writer), or nil.
// Callers relying on complete output must check it (os/exec may report only
// pipe-close exit).
func (w *Writer) Err() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

// NewBoundedWriter wraps w so at most max bytes are accepted in total;
// max <= 0 means accept nothing. Bytes past the cap are rejected with
// ErrOverflow (the accepted prefix is still written).
func NewBoundedWriter(w io.Writer, maxBytes int64) *Writer {
	return &Writer{w: w, rem: max(maxBytes, 0)}
}

func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return 0, w.err
	}
	allowed := p
	if int64(len(allowed)) > w.rem {
		allowed = allowed[:w.rem]
	}
	n, err := w.w.Write(allowed)
	w.rem = max(w.rem-int64(n), 0)
	switch {
	case err != nil:
		w.err = err
	case len(allowed) > n:
		w.err = io.ErrShortWrite
	case len(allowed) < len(p):
		w.err = ErrOverflow
	}
	return n, w.err
}

// stripControls drops C0/C1 controls (except \t) and bidi/format runes,
// replacing invalid UTF-8 bytes with U+FFFD on sight so raw bytes cannot
// recombine across dropped runes into a valid control (e.g. C2 + \x18 + 85).
func stripControls(b []byte) []byte {
	has := false
	for _, c := range b {
		if (c < 0x20 && c != '\t') || c == 0x7f || c >= 0x80 {
			has = true
			break
		}
	}
	if !has {
		return b
	}
	out := make([]byte, 0, len(b))
	for len(b) > 0 {
		r, size := utf8.DecodeRune(b)
		if r == utf8.RuneError && size == 1 {
			out = utf8.AppendRune(out, utf8.RuneError)
			b = b[1:]
			continue
		}
		if dropRune(r) {
			b = b[size:]
			continue
		}
		out = append(out, b[:size]...)
		b = b[size:]
	}
	return out
}

// dropRune is isControl plus the newline Snippet keeps for line-splitting callers.
func dropRune(r rune) bool { return isControl(r) || r == '\n' }

// isVariationSelector reports the emoji variation selector ranges: HasControl
// lets them through, and HasVariationSelector refuses them.
func isVariationSelector(r rune) bool {
	return (r >= 0xfe00 && r <= 0xfe0f) || (r >= 0xe0100 && r <= 0xe01ef)
}

// HasVariationSelector reports whether s carries a variation selector
// (U+FE00-U+FE0F or U+E0100-U+E01EF): invisible in most renderers yet a
// distinct code point, so "bo" + U+FE0F is not the login "bo". HasControl
// allows them for emoji, so a caller that refuses them (a login user or agent
// name, a provider handle) asks here.
func HasVariationSelector(s string) bool {
	if isASCII(s) {
		return false
	}
	return strings.ContainsFunc(s, isVariationSelector)
}
