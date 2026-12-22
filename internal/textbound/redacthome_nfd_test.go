package textbound

import (
	"os"
	"strings"
	"testing"
)

// An NFD spelling of $HOME in peer text must collapse too: macOS tools
// report paths NFD while $HOME/env may be NFC, and byte matching either
// spelling alone misses the other, leaking the home path.
func TestRedactHomeNFD(t *testing.T) {
	root := t.TempDir()
	nfcHome := root + "/caf\u00e9"
	nfdHome := root + "/cafe\u0301"
	if err := os.MkdirAll(nfcHome, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", nfcHome)
	s := "fatal: cannot change to '" + nfdHome + "/proj': No such"
	got := RedactHome(s)
	if got != "fatal: cannot change to '~/proj': No such" {
		t.Errorf("RedactHome(NFD) = %q, want ~/proj collapsed", got)
	}
	if strings.Contains(got, "caf") {
		t.Errorf("RedactHome leaked NFD home: %q", got)
	}
	sibling := nfcHome + "2/proj"
	if got := RedactHome(sibling); got != sibling {
		t.Errorf("RedactHome(sibling %q) = %q, want unchanged", sibling, got)
	}
}
