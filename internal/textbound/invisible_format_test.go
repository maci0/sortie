package textbound

import (
	"strings"
	"testing"
	"unicode"
)

// Invisible Cf/Mn runes (Arabic number/head marks, shorthand/musical
// format, tag characters, Mongolian free variation selectors) are dropped
// by IDNA mapping (two spellings collapse onto one A-label) and invisible in
// identifiers, so HasControl (the one session/branch/TERM gate) must refuse
// them and Snippet/TruncateBytes must not pass them to the terminal.
func TestInvisibleFormatRunesRefusedAndDropped(t *testing.T) {
	t.Parallel()
	for _, r := range []rune{
		0x0600, 0x0605, 0x06dd, 0x070f, 0x0890, 0x0891, 0x08e2,
		0x180b, 0x180c, 0x180d, 0x180f,
		0x1bca0, 0x1bca3, 0x1d173, 0x1d182,
		0xe0001, 0xe0020, 0xe0041, 0xe007f,
		0x3164, 0xffa0, 0xfff0, 0xfff8, 0xe0000, 0xe0002, 0xe001f, 0xe0080, 0xe00ff, 0xe01f0, 0xe0fff,
	} {
		s := "bo" + string(r) + "x"
		if !HasControl(s) {
			t.Errorf("HasControl(%q U+%04X) = false, want true", s, r)
		}
		if got := Snippet(s); strings.ContainsRune(got, r) {
			t.Errorf("Snippet kept U+%04X: %q", r, got)
		}
		if got := SingleLine(s); strings.ContainsRune(got, r) {
			t.Errorf("SingleLine kept U+%04X: %q", r, got)
		}
		if got := TruncateBytes([]byte(s), 512); strings.ContainsRune(got, r) {
			t.Errorf("TruncateBytes kept U+%04X: %q", r, got)
		}
		if got := TrimEnvToken(string(r) + "tok" + string(r)); strings.ContainsRune(got, r) {
			t.Errorf("TrimEnvToken kept edge U+%04X: %q", r, got)
		}
	}
	// A combining mark and an emoji variation selector are not format runes
	// for these gates: NFD é passes HasControl, and U+FE0F in an emoji
	// branch stays accepted (HasControl's VS exception).
	if HasControl("café") {
		t.Error("HasControl refused legitimate NFD combining mark")
	}
	if HasControl("✈️-fix") {
		t.Error("HasControl refused emoji VS-bearing branch")
	}
	// Every Unicode Format (Cf) code point (including Kaithi U+110BD/U+110CD
	// and Egyptian Hieroglyph format controls U+13430..U+1343F) must be gated.
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if !unicode.Is(unicode.Cf, r) {
			continue
		}
		s := "a" + string(r) + "b"
		if !HasControl(s) {
			t.Errorf("HasControl missed Cf U+%04X", r)
		}
		if got := Snippet(s); strings.ContainsRune(got, r) {
			t.Errorf("Snippet kept Cf U+%04X: %q", r, got)
		}
		if got := TruncateBytes([]byte(s), 64); strings.ContainsRune(got, r) {
			t.Errorf("TruncateBytes kept Cf U+%04X: %q", r, got)
		}
	}
}
