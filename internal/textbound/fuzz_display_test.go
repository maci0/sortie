package textbound

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// FuzzDisplayPathAndRedactHome fuzzes DisplayPath and RedactHome, the two
// renderers that keep a username-bearing $HOME out of shareable output
// (doctor text, bug reports). Input is operator/peer-shaped free text
// (env paths, git/tool snippets naming -C paths, remote errors) that may
// be invalid UTF-8, NFD, control-laden, or a $HOME sibling. Invariants:
// output is valid UTF-8, single-line, terminal-safe (no ESC/CR/LF or
// control/bidi/format runes), DisplayPath never leaks the literal home
// (NFC or NFD spelling) or its parent components past the trailing-two
// collapse, RedactHome never leaves a boundary-delimited home occurrence
// uncollapsed, and both are idempotent. The home used here is a fixed
// fake (never the real $HOME) so seeds carry no credential material.
func FuzzDisplayPathAndRedactHome(f *testing.F) {
	const home = "/home/fakeuser"
	sep := string(filepath.Separator)
	for _, s := range []string{
		home,
		home + sep + ".ssh" + sep + "id_ed25519",
		home + "2" + sep + "key",
		"/home/other/.ssh/id_ed25519",
		"relative.toml",
		"",
		".",
		"/",
		"..",
		home + sep + "a\x1b[31mred\nfake line\u202egnop",
		"/x/y/z\xffbad\x80utf8",
		"pre " + home + sep + "repo post " + home + "2" + sep + "sib " + home,
		strings.Repeat("a"+sep, 40) + "tail",
		home + sep + ".." + sep + "up",
		"  padded  ",
		home + sep + "café",
		"/a/b",
	} {
		f.Add(s)
		// NFD spelling of the same home path: NFC-collapse must catch it.
		f.Add(norm.NFD.String(s))
	}
	f.Fuzz(func(t *testing.T, in string) {
		if len(in) > 4096 {
			return
		}
		t.Setenv("HOME", home)
		// Guard: UserHomeDir must honour the fake home on this GOOS (on
		// Windows it reads USERPROFILE); if the env disagrees, the home
		// assertions below would be vacuous, so skip like a broken env.
		if got, err := os.UserHomeDir(); err != nil || norm.NFC.String(got) != home {
			t.Skipf("HOME override not honoured (%q, %v)", got, err)
		}
		nh := norm.NFC.String(home)

		dp := DisplayPath(in)
		if !utf8.ValidString(dp) {
			t.Fatalf("DisplayPath(%q) = %q, want valid UTF-8", in, dp)
		}
		if strings.ContainsAny(dp, "\n\r\x1b") {
			t.Fatalf("DisplayPath(%q) = %q, kept newline/CR/ESC", in, dp)
		}
		for _, r := range dp {
			if r == utf8.RuneError {
				continue // U+FFFD marks a control/invalid byte: safe by design.
			}
			if isControl(r) || (unicode.IsControl(r) && r != '\t') {
				t.Fatalf("DisplayPath(%q) = %q, kept control/format %U", in, dp, r)
			}
		}
		// The literal home (either normalization) must never survive.
		if strings.Contains(dp, home) || strings.Contains(dp, norm.NFD.String(home)) {
			t.Fatalf("DisplayPath(%q) = %q, leaks home %q", in, dp, home)
		}
		// Non-home collapse keeps only the trailing two components. The
		// oracle recomputes that collapse on the cleaned input and requires
		// equality (after SingleLine): a substring check for early
		// components false-fires when a dropped component's text equals a
		// kept one (all-"a" paths). Home-collapsed output (~...) carries
		// the full home-relative tail, so there the oracle is
		// output[1:] == SingleLine(Rel(home, in)). DisplayPath output is
		// display text, not a path, so re-rendering "~/x" need not be
		// idempotent.
		if strings.HasPrefix(dp, "~") {
			p2 := strings.ToValidUTF8(in, "�")
			if rel, err := filepath.Rel(norm.NFC.String(home), norm.NFC.String(p2)); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+sep) {
				want := "~"
				if rel != "." {
					want += sep + SingleLine(rel)
				}
				if dp != want {
					t.Fatalf("DisplayPath(%q) = %q, want home-collapsed %q", in, dp, want)
				}
			}
		} else {
			clean := filepath.Clean(strings.ToValidUTF8(in, "�"))
			parts := strings.Split(clean, sep)
			joined := filepath.Base(clean)
			if len(parts) >= 2 {
				joined = strings.Join(parts[len(parts)-2:], sep)
			}
			if want := SingleLine(joined); dp != want {
				t.Fatalf("DisplayPath(%q) = %q, want trailing-two collapse %q", in, dp, want)
			}
		}

		rh := RedactHome(in)
		if !utf8.ValidString(rh) && utf8.ValidString(in) {
			t.Fatalf("RedactHome(valid %q) = %q, want valid UTF-8", in, rh)
		}
		// No boundary-delimited home occurrence may remain: every NFC home
		// occurrence in the output must be followed by a non-separator,
		// the $HOME2 sibling shape RedactHome deliberately keeps.
		for rest := norm.NFC.String(rh); ; {
			i := strings.Index(rest, nh)
			if i < 0 {
				break
			}
			tail := rest[i+len(nh):]
			if tail == "" || strings.HasPrefix(tail, sep) {
				t.Fatalf("RedactHome(%q) = %q, boundary-delimited home left", in, rh)
			}
			rest = tail
		}
		if again := RedactHome(rh); again != rh {
			t.Fatalf("RedactHome not idempotent: %q -> %q -> %q", in, rh, again)
		}
		// SingleLine joins the same sinks: no newline may survive.
		if sl := SingleLine(in); strings.ContainsAny(sl, "\n\r\x1b") {
			t.Fatalf("SingleLine(%q) = %q, kept newline/CR/ESC", in, sl)
		}
	})
}
