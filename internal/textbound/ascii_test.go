package textbound

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

func TestASCIIFastPathEquivalence(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	_, _ = normalizedHome(home)

	samples := []string{
		"",
		"a",
		"hello world",
		"  leading and trailing \t\n\v\f\r ",
		"tab\tand\nnewline",
		"cr\rhere",
		"del\x7fhere",
		"esc\x1b[31mred",
		"nbsp\u00a0hello\u00a0",
		"nel\u0085hello\u0085",
		"bom\ufeffhello\ufeff",
		"vs\ufe0fhello",
		"emoji👍\ufe0f",
		"cafe\u0301",
		"bad\xffutf8",
		home,
		home + "/.sortie/123/run.log",
		home + "2/.sortie/123/run.log",
		filepath.Join(home, "sub", "file.txt"),
		"/var/log/sortie/session/run.log",
		"error: " + home + "/foo: permission denied",
		"error: " + home + "x/foo",
		"error: " + home + ". ",
		"error: '" + home + "'",
	}

	for _, s := range samples {
		wantHasCtrl := false
		for _, r := range s {
			if r < 0x20 || (r >= 0x7f && r <= 0x9f) || isFormat(r) && !isVariationSelector(r) {
				wantHasCtrl = true
				break
			}
		}
		if got := HasControl(s); got != wantHasCtrl {
			t.Errorf("HasControl(%q) = %v, want %v", s, got, wantHasCtrl)
		}

		wantVS := strings.ContainsFunc(s, isVariationSelector)
		if got := HasVariationSelector(s); got != wantVS {
			t.Errorf("HasVariationSelector(%q) = %v, want %v", s, got, wantVS)
		}

		wantTrim := strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || isFormat(r) })
		if got := TrimEnvToken(s); got != wantTrim {
			t.Errorf("TrimEnvToken(%q) = %q, want %q", s, got, wantTrim)
		}

		if isASCII(s) && norm.NFC.String(s) != s {
			t.Errorf("isASCII(%q) true but NFC differs", s)
		}
	}

	// Ensure DisplayPath and RedactHome agree with non-fast-path NFC handling
	// on root home as well.
	t.Setenv("HOME", string(os.PathSeparator))
	msg := "cafe\u0301 /tmp/a"
	if got := RedactHome(msg); got != msg {
		t.Errorf("RedactHome(root, %q) = %q, want unchanged", msg, got)
	}
	if got := TruncateBytes([]byte("abcdef"), 0); got != "" {
		t.Errorf("TruncateBytes(0) = %q, want empty", got)
	}
	if got := TruncateBytes([]byte("abcdef"), 3); got != "abc" {
		t.Errorf("TruncateBytes(3) = %q, want %q", got, "abc")
	}
}
