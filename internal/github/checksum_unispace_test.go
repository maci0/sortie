package github

import (
	"strings"
	"testing"
)

// A checksums file whose hash/name separator is a Unicode space (NBSP
// from a Windows editor/clipboard round-trip) must still verify: the
// separator scan is by rune; a search for ASCII space misses the line
// and reports "no checksum".
func TestChecksumForUnicodeSpaceSeparator(t *testing.T) {
	t.Parallel()
	sum := strings.Repeat("ab", 32)
	for _, text := range []string{
		sum + "\u00a0\u00a0gauntlet_1.0_linux_amd64\n",
		sum + "\u2003gauntlet_1.0_linux_amd64\n",
		sum + " \u00a0*gauntlet_1.0_linux_amd64\n",
	} {
		got, err := checksumFor([]byte(text), "gauntlet_1.0_linux_amd64")
		if err != nil || got != sum {
			t.Errorf("checksumFor(%q) = %q, %v; want %q", text, got, err, sum)
		}
	}
}
