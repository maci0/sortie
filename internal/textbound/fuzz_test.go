package textbound

import (
	"bytes"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// FuzzTruncateBytes fuzzes TruncateBytes. Its input is untrusted peer text
// (remote stderr, provider error bodies) that reaches the operator terminal
// and logs, so the result must never carry a control, bidi/format rune,
// ESC/CR/LF that survived stripping, a split rune, or more than maxBytes
// after trimming, and stripping must be idempotent.
func FuzzTruncateBytes(f *testing.F) {
	for _, s := range []string{
		"hello",
		"ok\x1b]8;;https://evil.example\x07click\x1b]8;;\x07\x1b[2J overwritten\rFAKE\nLOG\x1b[31mred\u202egnop\u202c",
		"a\tb",
		strings.Repeat("a", 511) + "é" + strings.Repeat("b", 100),
		strings.Repeat("x", 510) + "😀😀",
		"\x1b[31mred\x1b[0m",
		"\x1b]52;c;ZXZpbA==\x07copied",
		"\xff\xfe invalid \xc3( utf8",
		"  padded  ",
		"\u202e gnop \u202c",
		"",
		"\x00\x01\x7f\x80\x9f controls",
	} {
		f.Add([]byte(s), 512)
		f.Add([]byte(s), 0)
		f.Add([]byte(s), 5)
	}
	f.Fuzz(func(t *testing.T, in []byte, max int) {
		if len(in) > 4096 {
			return
		}
		// Keep max in a sane display range; negative exercises the clamp.
		if max > 8192 {
			max = 8192
		}
		got := TruncateBytes(in, max)
		if max >= 0 && len(got) > max {
			t.Fatalf("TruncateBytes(len %d, %d) = %d bytes %q, want <= max", len(in), max, len(got), got)
		}
		if max <= 0 && got != "" {
			t.Fatalf("TruncateBytes(_, %d) = %q, want empty", max, got)
		}
		if !utf8.ValidString(got) {
			t.Fatalf("TruncateBytes(%q, %d) = %q, want valid UTF-8", in, max, got)
		}
		for _, r := range got {
			if r == utf8.RuneError {
				// Only a genuine invalid input byte may survive as
				// RuneError; a cut must never manufacture one. When the
				// whole input fit under the cap, a RuneError in the output
				// requires invalid UTF-8 input.
				if max >= len(in) && utf8.Valid(in) {
					t.Fatalf("TruncateBytes manufactured U+FFFD from valid input %q: %q", in, got)
				}
				continue
			}
			if isControl(r) || r == '\r' || r == '\n' {
				t.Fatalf("TruncateBytes(%q, %d) kept control/format rune %U in %q", in, max, r, got)
			}
			if unicode.IsControl(r) && r != '\t' {
				t.Fatalf("TruncateBytes(%q, %d) kept unicode control %U in %q", in, max, r, got)
			}
		}
		// Interior invalid bytes become U+FFFD (stripControls), and no
		// ESC may survive regardless of validity: the result is always
		// valid UTF-8.
		if strings.ContainsRune(got, 0x1b) {
			t.Fatalf("TruncateBytes(%q, %d) kept ESC: %q", in, max, got)
		}
		// A valid-UTF-8 input that fits must not lose non-control text:
		// stripping only drops controls/format, so letters survive.
		if utf8.Valid(in) && len(in) <= max && max > 0 {
			want := strings.Builder{}
			for _, r := range string(in) {
				// TruncateBytes drops every C0 except tab (incl. \n, \r):
				// isControl spares \n for Snippet, so exclude it here too.
				if !isControl(r) && r != '\r' && r != '\n' {
					want.WriteRune(r)
				}
			}
			if got != strings.TrimSpace(want.String()) {
				t.Fatalf("TruncateBytes(%q, %d) = %q, want stripped %q", in, max, got, strings.TrimSpace(want.String()))
			}
		}
		// Idempotent: re-truncating the display string changes nothing.
		if again := TruncateBytes([]byte(got), max); again != got {
			t.Fatalf("TruncateBytes not idempotent: %q -> %q -> %q", in, got, again)
		}
	})
}

// FuzzBoundedWriterAndSnippet fuzzes the writer cap and the two display
// sanitizers together: a BoundedWriter over fuzzed chunks must never accept
// more than its cap, must surface ErrOverflow once past it, and must never
// crash on zero/negative caps or empty writes; Snippet on the same bytes
// must not leak ESC or CR and must stay valid UTF-8 when the input was.
func FuzzBoundedWriterAndSnippet(f *testing.F) {
	for _, s := range []string{
		"hello",
		"\x1b[31mred\x1b[0m plain",
		"\x1b]8;;http://evil\x07link\x1b]8;;\x07",
		"line one\r\nline two\x1b[2Kthird",
		"trailing escape\x1b",
		"\xffbad\x80utf8",
		"",
		"no escapes at all",
		"\x1b incomplete csi \x1b[",
		"\x1b]unterminated osc",
	} {
		f.Add([]byte(s), int64(8))
		f.Add([]byte(s), int64(0))
	}
	f.Fuzz(func(t *testing.T, in []byte, max int64) {
		if len(in) > 4096 {
			return
		}
		if max > 1<<20 {
			max = 1 << 20
		}
		var buf bytes.Buffer
		w := NewBoundedWriter(&buf, max)
		// Feed in two chunks so the cap boundary falls mid-stream.
		half := len(in) / 2
		_, _ = w.Write(in[:half])
		_, _ = w.Write(in[half:])
		capv := max
		if capv < 0 {
			capv = 0
		}
		if int64(buf.Len()) > capv {
			t.Fatalf("BoundedWriter(max %d) accepted %d bytes from %q", max, buf.Len(), in)
		}
		if int64(len(in)) > capv && w.Err() == nil {
			t.Fatalf("BoundedWriter(max %d) swallowed %d bytes with no error", max, len(in))
		}
		if buf.String() != string(in[:min(int64(len(in)), capv)]) {
			t.Fatalf("BoundedWriter prefix mismatch: got %q want prefix of %q", buf.String(), in)
		}
		// Snippet: replaces controls and invalid bytes with U+FFFD;
		// never ESC/CR, and always valid UTF-8 (valid input included).
		sn := Snippet(string(in))
		if strings.ContainsRune(sn, 0x1b) || strings.ContainsRune(sn, '\r') {
			t.Fatalf("Snippet(%q) kept ESC/CR: %q", in, sn)
		}
		if !utf8.ValidString(sn) {
			t.Fatalf("Snippet(%q) invalid UTF-8: %q", in, sn)
		}
		for _, r := range sn {
			if isControl(r) && r != '\t' && r != '\n' {
				t.Fatalf("Snippet(%q) kept control %U: %q", in, r, sn)
			}
		}
	})
}
