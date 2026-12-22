package vm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReadCappedKeyBoundsKeyReads pins the private-key read bound: Dial
// reads the key on every probe, so an oversized/corrupt key file must fail
// fast instead of buffering whole before ParsePrivateKey.
func TestReadCappedKeyBoundsKeyReads(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "id")
	if err := os.WriteFile(p, []byte(strings.Repeat("k", maxKeyBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readCappedKey(p); err == nil {
		t.Fatal("oversized key: want error")
	}
	if err := os.WriteFile(p, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := readCappedKey(p)
	if err != nil || string(b) != "short" {
		t.Fatalf("small key: b=%q err=%v", b, err)
	}
}
