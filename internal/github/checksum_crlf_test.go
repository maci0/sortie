package github

import (
	"strings"
	"testing"
)

// A checksums.txt saved with CRLF endings (a Windows checkout, an editor
// on another platform) still verifies: bufio.Scanner's ScanLines strips
// the trailing CR; splitting on "\n" would fail every download there.
func TestChecksumForCRLF(t *testing.T) {
	t.Parallel()
	sum := strings.Repeat("ab", 32)
	for _, text := range []string{
		sum + "  gauntlet_1.0_linux_amd64\r\n",
		sum + " *gauntlet_1.0_linux_amd64\r\ndeadbeef  other\r\n",
		"deadbeef  other\r\n" + sum + "  gauntlet_1.0_linux_amd64\r\n",
	} {
		got, err := checksumFor([]byte(text), "gauntlet_1.0_linux_amd64")
		if err != nil || got != sum {
			t.Errorf("checksumFor CRLF %q = %q, %v; want %q", text, got, err, sum)
		}
	}
}
