package vm

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// authFor must fail closed on an unknown transport: falling through to
// auth() would offer file+agent keys to a dial path with no defined
// authentication contract.
func TestAuthForUnknownTransport(t *testing.T) {
	t.Setenv("SORTIE_SSH_KEY", filepath.Join(t.TempDir(), "missing"))
	t.Setenv("SSH_AUTH_SOCK", "")
	if _, _, err := authFor(t.Context(), "carrier-pigeon"); err == nil || !strings.Contains(err.Error(), "unknown transport") {
		t.Errorf("authFor(carrier-pigeon) err = %v, want unknown transport", err)
	}
	s := Conn{ID: "20261207-150405", Transport: "carrier-pigeon", Addr: "127.0.0.1:1", User: "me"}
	if _, err := Dial(context.Background(), s); err == nil || !strings.Contains(err.Error(), "unknown transport") {
		t.Errorf("Dial unknown transport err = %v, want unknown transport", err)
	}
}
