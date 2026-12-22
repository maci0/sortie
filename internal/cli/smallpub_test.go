package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/textbound"
)

// doctor's sibling .pub read is bounded; an oversized sibling reads as absent
// (error), not buffered.
func TestReadSmallPubBoundsSiblingRead(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "id.pub")
	if err := os.WriteFile(p, []byte(strings.Repeat("p", maxPubKeyBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := textbound.ReadCappedFile(p, maxPubKeyBytes); !errors.Is(err, textbound.ErrFileTooLarge) {
		t.Fatalf("oversized .pub: err=%v, want ErrFileTooLarge", err)
	}
	if err := os.WriteFile(p, []byte("ssh-ed25519 AAAA"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := textbound.ReadCappedFile(p, maxPubKeyBytes)
	if err != nil || string(b) != "ssh-ed25519 AAAA" {
		t.Fatalf("small .pub: b=%q err=%v", b, err)
	}
}
