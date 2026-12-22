package textbound

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// A legal POSIX filename with invalid-UTF-8 bytes must not reach
// shareable output (bug reports) as raw 0xFF mojibake/terminal garbage.
// Each invalid byte becomes U+FFFD; valid paths are untouched.
func TestDisplayPathInvalidUTF8(t *testing.T) {
	t.Parallel()
	got := DisplayPath("/home/\xffproj")
	if !utf8.ValidString(got) {
		t.Errorf("DisplayPath invalid-UTF8 = %q, want valid UTF-8", got)
	}
	if strings.Contains(got, "\xff") || !strings.ContainsRune(got, '\ufffd') {
		t.Errorf("DisplayPath = %q, want U+FFFD replacement, no raw 0xFF", got)
	}
	if got := DisplayPath("/opt/caf\u00e9/x"); got != "caf\u00e9/x" {
		t.Errorf("DisplayPath valid = %q, want caf\u00e9/x untouched", got)
	}
}
