package github

import (
	"encoding/hex"
	neturl "net/url"
	"strings"
	"testing"
)

// FuzzSafeDownloadURL fuzzes the download-URL allowlist. URLs come from
// release assets in an API response and from redirect hops; a hostile
// response must not bounce the client (no token, but it writes an
// executable) to non-HTTPS or off-allowlist hosts. Anything accepted must
// re-parse to https on an allowlisted hostname.
func FuzzSafeDownloadURL(f *testing.F) {
	for _, s := range []string{
		"https://github.com/maci0/sortie/releases/download/v1.0.0/sortie_1.0.0_linux_amd64",
		"https://objects.githubusercontent.com/github-production-release-asset/1/x?auth=1",
		"https://foo.githubusercontent.com/x",
		"https://githubusercontent.com/x",
		"https://github.com@evil.example/x",
		"https://evil.example#@github.com/x",
		"https://github.com.evil.example/x",
		"https://evilgithubusercontent.com/x",
		"http://github.com/x",
		"https://127.0.0.1/x",
		"https://[::1]/x",
		"https://GITHUB.COM/x",
		"https://github.com./x",
		"",
		"://",
		"https://",
		"https://github.com%09@evil.example/x",
		"https://user:pass@github.com/x",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 512 {
			return
		}
		if !New("").urlAllowed(raw) {
			return
		}
		u, err := neturl.Parse(raw)
		if err != nil {
			t.Fatalf("urlAllowed(%q) accepted, but net/url Parse fails: %v", raw, err)
		}
		if u.Scheme != "https" {
			t.Fatalf("urlAllowed(%q) accepted scheme %q, want https", raw, u.Scheme)
		}
		host := u.Hostname()
		switch host {
		case "github.com", "api.github.com", "objects.githubusercontent.com", "githubusercontent.com":
		default:
			if !strings.HasSuffix(host, ".githubusercontent.com") {
				t.Fatalf("urlAllowed(%q) accepted host %q off allowlist", raw, host)
			}
		}
	})
}

// FuzzChecksumFor fuzzes the checksums-file parser. The file comes from
// the same release as the binary it verifies, so a malformed or spoofed
// file must never yield a digest for a name it does not list, nor a
// non-hex or wrong-length "digest" that later compares equal to a real
// SHA-256. Anything returned must be 64 lowercase hex chars from the hash
// field of a line naming bin.
func FuzzChecksumFor(f *testing.F) {
	sum := strings.Repeat("ab", 32)
	for _, s := range []string{
		sum + "  gauntlet_1.0.0_linux_amd64\n",
		sum + " *gauntlet_1.0.0_linux_amd64\n",
		strings.ToUpper(sum) + "  gauntlet_1.0.0_linux_amd64\r\n",
		"deadbeef  short\n" + sum + "  other.bin\n",
		strings.Repeat("z", 64) + "  gauntlet_1.0.0_linux_amd64\n",
		sum + "  gauntlet_1.0.0_linux_amd64 \n",
		sum + " gauntlet_1.0.0_linux_amd64\n",
		"",
		"\n\n",
		sum + "  gauntlet_1.0.0_linux_amd64",
		strings.Repeat("a", 1<<20) + "\n" + sum + "  gauntlet_1.0.0_linux_amd64\n",
	} {
		f.Add([]byte(s), "gauntlet_1.0.0_linux_amd64")
		f.Add([]byte(s), "other.bin")
	}
	f.Fuzz(func(t *testing.T, text []byte, name string) {
		if len(text) > 1<<20 || len(name) > 256 {
			return
		}
		got, err := checksumFor(text, name)
		if err != nil {
			if got != "" {
				t.Fatalf("checksumFor(_, %q) = %q with err %v, want empty", name, got, err)
			}
			return
		}
		if len(got) != 64 {
			t.Fatalf("checksumFor(_, %q) = %q, want 64 hex chars", name, got)
		}
		if _, derr := hex.DecodeString(got); derr != nil {
			t.Fatalf("checksumFor(_, %q) = %q, not hex: %v", name, got, derr)
		}
		if got != strings.ToLower(got) {
			t.Fatalf("checksumFor(_, %q) = %q, want lowercase", name, got)
		}
		// The digest must come from a line in text naming exactly name:
		// hash, one space, optional space or '*', then name (CRLF tolerated).
		found := false
		for line := range strings.SplitSeq(string(text), "\n") {
			line = strings.TrimSuffix(line, "\r")
			h, rest, ok := strings.Cut(line, " ")
			if !ok || len(h) != 64 || !strings.EqualFold(h, got) {
				continue
			}
			rest = strings.TrimPrefix(rest, " ")
			rest = strings.TrimPrefix(rest, "*")
			if rest == name {
				found = true
			}
		}
		if !found {
			t.Fatalf("checksumFor(_, %q) = %q, but no line in %q names it with that hash", name, got, text)
		}
	})
}
