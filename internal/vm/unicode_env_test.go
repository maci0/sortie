package vm

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestKeyPathPreservesUnicodeSpacePrefix(t *testing.T) {
	// An NBSP-prefixed path is distinct (if odd); ASCII trim must keep it.
	t.Setenv("SORTIE_SSH_KEY", "\u00a0/my key")
	if got := KeyPath(); got != "\u00a0/my key" {
		t.Errorf("KeyPath NBSP = %q, want preserved", got)
	}
	// ASCII padding still trimmed (config_test.go).
	t.Setenv("SORTIE_SSH_KEY", "  /keys/id  ")
	if got := KeyPath(); got != "/keys/id" {
		t.Errorf("KeyPath ASCII padded = %q", got)
	}
	t.Setenv("SORTIE_SSH_KEY", "   ")
	if !strings.HasSuffix(KeyPath(), filepath.Join(".ssh", "id_ed25519")) {
		t.Errorf("KeyPath default = %q", KeyPath())
	}
}
