package textbound

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// Peer bodies stop being valid UTF-8 at the first latin-1 byte: a
// GitHub/ntfy/grok error body or remote stderr echoing a POSIX filename with
// raw 0xFF bytes must render as U+FFFD in the error the operator
// reads/pastes. Snippet (fast path and strings.Map path alike) and
// TruncateBytes always emit valid UTF-8, one U+FFFD per invalid byte,
// matching DisplayPath's shareable-path rule, so the encoding never depends
// on an unrelated control byte in the same body.
func TestSnippetAndTruncateReplaceInvalidUTF8(t *testing.T) {
	t.Parallel()
	for _, in := range []string{
		"\xff\xfe hi",
		"a\xffb",
		"\xffhi",
		"bad \xff\xfe body",
		"\xc3\x28 invalid sequence",
		"\x80\x80\x80",
	} {
		if got := Snippet(in); !utf8.ValidString(got) {
			t.Errorf("Snippet(%q) = %q, want valid UTF-8", in, got)
		}
		if got := TruncateBytes([]byte(in), 512); !utf8.ValidString(got) {
			t.Errorf("TruncateBytes(%q) = %q, want valid UTF-8", in, got)
		}
		if got := SingleLine(in); !utf8.ValidString(got) {
			t.Errorf("SingleLine(%q) = %q, want valid UTF-8", in, got)
		}
	}
	// One replacement per invalid byte, letters preserved.
	if got := Snippet("a\xffb"); got != "a\ufffdb" {
		t.Errorf("Snippet(a<0xFF>b) = %q, want a<U+FFFD>b", got)
	}
	if got := TruncateBytes([]byte("a\xffb"), 512); got != "a\ufffdb" {
		t.Errorf("TruncateBytes(a<0xFF>b) = %q, want a<U+FFFD>b", got)
	}
	// A genuine U+FFFD is preserved, not doubled.
	if got := Snippet("a\ufffdb"); got != "a\ufffdb" {
		t.Errorf("Snippet(genuine U+FFFD) = %q", got)
	}
	// Valid text (including astral characters) untouched.
	for _, in := range []string{"caf\u00e9", "emoji \U0001f600 ok", "a\tb"} {
		if got := Snippet(in); got != strings.TrimSpace(in) {
			t.Errorf("Snippet(valid %q) = %q", in, got)
		}
	}
	// A cut must neither manufacture a replacement rune from a straddle nor
	// resurrect one it dropped half of: the replacement for a straddled
	// invalid byte at the cap is dropped with its tail.
	got := TruncateBytes([]byte("aaaa\xff"), 5)
	if !utf8.ValidString(got) || len(got) > 5 {
		t.Errorf("TruncateBytes cut at invalid byte = %q (%d bytes), want valid and <=5", got, len(got))
	}
	// Idempotent: sanitized output re-sanitizes to itself.
	for _, in := range []string{"\xff\xfe hi", "a\xffb"} {
		g1 := TruncateBytes([]byte(in), 512)
		if g2 := TruncateBytes([]byte(g1), 512); g2 != g1 {
			t.Errorf("TruncateBytes not idempotent: %q -> %q -> %q", in, g1, g2)
		}
		s1 := Snippet(in)
		if s2 := Snippet(s1); s2 != s1 {
			t.Errorf("Snippet not idempotent: %q -> %q -> %q", in, s1, s2)
		}
	}
	// Synthesis hazard: C2, a dropped control, then 85 must not form
	// U+0085 in the output.
	got = TruncateBytes([]byte("\xc2\x18\x85hi"), 512)
	if strings.ContainsRune(got, '\u0085') || !utf8.ValidString(got) {
		t.Errorf("TruncateBytes synthesis case = %q, want no U+0085 and valid UTF-8", got)
	}
}
