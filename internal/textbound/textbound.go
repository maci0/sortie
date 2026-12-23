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

// TruncateBytes returns b as a string capped at maxBytes bytes, trimmed of
// surrounding space. The cut never splits a UTF-8 sequence: a multi-byte rune
// straddling the limit (common in non-ASCII error bodies) is dropped rather
// than left as a trailing U+FFFD. Controls are stripped first
// (stripControls): untrusted error bodies reach the operator terminal and
// logs, so ESC/CSI/OSC sequences (clear screen, hyperlinks, title spoofing,
// OSC 52 clipboard writes) and CR/LF log-line breaks must not survive.
// Invalid bytes become U+FFFD (one per byte) before the cut, never
// manufactured by it, so the result is always valid UTF-8, even without a
// control (DisplayPath's rule; these errors land in bug reports).
func TruncateBytes(b []byte, maxBytes int) string {
	if maxBytes < 0 {
		maxBytes = 0
	}
	b = stripControls(b)
	return strings.TrimSpace(truncateBytes(b, maxBytes))
}

// Snippet returns s trimmed, with C0/C1 controls (except tab/newline), CR,
// bidi/format runes and invalid UTF-8 bytes (one per byte) replaced by
// U+FFFD, for untrusted text reaching the operator's terminal/log (remote
// stderr, provider CLI output). Use instead of TrimSpace, which leaves
// interior ESC/OSC intact. The bidi/format set matches dropRune
// (TruncateBytes), so a "gnop" wrapped in U+202E is caught here too. Callers
// that parse (grok launch) must parse the raw output: a U+FFFD for CR would
// glue onto the last JSON line and fail the parse.
func Snippet(s string) string { return strings.TrimSpace(stripControlsString(s)) }

// HasControl reports whether s carries a C0/C1 control or an invisible
// format rune (isFormat minus variation selectors: a legit emoji branch/user
// token can carry U+FE0F). It is the single rule for session field
// validation, gitrepo's branch gate and vm's TERM check, which gate
// operator-chosen values reaching remote shell commands, paths or a pty
// request: a value smuggling bidi/zero-width/format runes past display and
// log review must be refused identically everywhere. isFormat includes
// U+2028/U+2029, U+034F, U+115F/U+1160, U+17B4/U+17B5 and the annotation
// controls; callers that also refuse whitespace check unicode.IsSpace.
func HasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) || isFormat(r) && !isVariationSelector(r) {
			return true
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

// SingleLine is Snippet with newlines collapsed to spaces, for single-line
// display. Errors and shareable messages embed operator-chosen text (env
// paths, CLI banners, remote subjects) and may be wrapped with %w and printed
// far from the sink, so an embedded newline must not forge a second log line
// nor an escape repaint the terminal. Snippet keeps newlines for callers that
// split by line.
func SingleLine(s string) string {
	// ReplaceAll returns s itself when no newline is present.
	return strings.ReplaceAll(Snippet(s), "\n", " ")
}

// TrimEnvToken trims surrounding Unicode whitespace and invisible format
// runes from a non-path env/flag token (backend names, GH tokens, TERM), so
// an NBSP-padded or BOM-prefixed token does not fail as unknown. Path envs
// keep the ASCII-only trim: a leading NBSP is a real path character.
func TrimEnvToken(s string) string {
	return strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || isFormat(r) })
}

// isFormat reports invisible runes that can spoof displayed text; dropRune
// and isControl share it so Snippet and TruncateBytes cannot diverge. ZWJ
// (U+200D) inside emoji is included: snippets are error text, not
// identifiers.
//
// Beyond Cf (bidi/zero-width/BOM), it covers invisible runes IDNA/terminal
// renderers silently drop or treat as breaks: Unicode's
// Other_Default_Ignorable_Code_Point (U+034F combining grapheme joiner, the
// blank Hangul fillers U+115F, U+1160, U+3164 and U+FFA0, Khmer inherent
// aq/aa U+17B4/U+17B5, and reserved code points such as U+2065),
// U+180E (Mongolian vowel separator, Cf), variation selectors
// U+FE00..U+FE0F and U+E0100..U+E01EF (Mn; invisible apart from emoji
// presentation, which error snippets do not preserve), and U+2028/U+2029
// (Zl/Zp): interior ones forge a second visual/log line like LF, so
// SingleLine must replace them, not only TrimSpace the ends.
//
// Also included: Cf Arabic number/head marks (U+0600..U+0605, U+06DD,
// U+070F, U+0890..U+0891, U+08E2), shorthand/musical format
// (U+1BCA0..U+1BCA3, U+1D173..U+1D182) and tag characters (U+E0001,
// U+E0020..U+E007F): invisible in identifiers and error text and dropped by
// IDNA mapping, so a host or user carrying one aliases onto the spelling
// without it. Likewise Mongolian free variation selectors (U+180B..U+180D,
// U+180F, Mn): IDNA drops them ("bo\u180bcher" maps to "bocher.example"),
// collapsing two spellings onto one A-label. HasControl exempts only
// FE00..FE0F/E0100..E01EF for emoji, so it refuses the Mongolian selectors;
// no legit emoji sequence uses them.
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

// isGraphemeTailRune reports runes that only extend the preceding base:
// combining marks (Mn/Me/Mc), Hangul Jamo vowel/trailing consonants, and
// emoji skin-tone modifiers. ZWJ/variation selectors never reach here
// (stripControls dropped them), so ZWJ sequences are already split; this
// only avoids stranding a base without its tail. Known limit: a cut after an
// Indic virama keeps the dangling base+virama half-conjunct (UAX #29 GB9c
// would drop it); the fix needs the Indic_Conjunct_Break=Linker table,
// which neither the stdlib nor x/text exposes, and waits for an
// authoritative source rather than a hand-copied table.
func isGraphemeTailRune(r rune) bool {
	return unicode.In(r, unicode.Mn, unicode.Me, unicode.Mc) ||
		(r >= 0x1160 && r <= 0x11ff) || (r >= 0x1f3fb && r <= 0x1f3ff)
}

func truncateBytes(b []byte, maxBytes int) string {
	if len(b) <= maxBytes {
		return string(b)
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
	// A rune-boundary cut can still split a grapheme cluster, which only the
	// rune after the cut tells: 511*"a" + "e" + U+0301 at max 512 must not
	// keep a bare "e" (a different letter), while without the mark the "e"
	// stays. If that rune extends the last kept cluster (extendsGrapheme),
	// drop the whole cluster. An invalid byte there extends nothing.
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

// drainCapBytes bounds how much of an HTTP body is discarded so the
// keep-alive connection can be reused. Past it the transport closes the
// connection (correct, just not reusable).
const drainCapBytes = 1 << 20

// readSnippet reads up to max bytes from r for display, then drains up to
// drainCapBytes more for connection reuse. It returns the untrimmed display
// bytes and the read error, else the drain error: a truncated body is why a
// status error often carries no hint, so callers join the error to the
// status, and a drain error means the body was incomplete even if its head
// was not.
func readSnippet(r io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, max))
	_, derr := io.Copy(io.Discard, io.LimitReader(r, drainCapBytes))
	if err != nil {
		return b, err
	}
	return b, derr
}

// DrainBody reads r to EOF (bounded by drainCapBytes) so its connection
// returns to the pool. Callers that decode a capped prefix (a JSON
// LimitReader) or bail early (an oversized poll, a conflict) leave a tail; a
// bare Close then discards the connection and the next retry pays a fresh
// TCP+TLS handshake.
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

// Writer adapts an io.Writer with a hard byte cap shared across calls.
// Write and Err are safe for concurrent use: exec.Cmd serializes a Writer
// shared by Stdout and Stderr, but x/crypto/ssh copies both from separate
// goroutines, which would race the cap check, inner write (usually a
// bytes.Buffer) and error state.
type Writer struct {
	mu  sync.Mutex
	w   io.Writer
	rem int64
	err error
}

// Err returns the first error Write hit (ErrOverflow or the inner
// writer's), or nil. Callers whose success depends on the captured bytes
// must check it: os/exec may report a pipe-close exit instead of the copy
// error, passing truncated output as success.
func (w *Writer) Err() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

// NewBoundedWriter wraps w so at most max bytes are accepted in total;
// max <= 0 means accept nothing. Bytes past the cap are rejected with
// ErrOverflow (the accepted prefix is still written).
func NewBoundedWriter(w io.Writer, max int64) *Writer {
	if max < 0 {
		max = 0
	}
	return &Writer{w: w, rem: max}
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
	w.rem -= int64(n)
	if w.rem < 0 {
		w.rem = 0
	}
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

// stripControls drops C0/C1 controls except tab, and bidi/format runes that
// can spoof displayed text. Invalid UTF-8 bytes become U+FFFD (one per
// byte, as in Snippet and DisplayPath) on sight: kept raw, they would reach
// the terminal and could combine across a dropped rune into a valid control
// (C2, a dropped \x18, then 85 forms U+0085).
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
func HasVariationSelector(s string) bool { return strings.ContainsFunc(s, isVariationSelector) }
