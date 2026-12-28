package vm

import (
	"path/filepath"
	"strings"
	"testing"
)

// Key-path failures (doctor output is shareable bug-report text) never
// carry the raw $HOME path, including via the %w-wrapped os error.
func TestKeyErrorsCollapseHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SSH_AUTH_SOCK", "")
	key := filepath.Join(home, ".ssh", "id_ed25519")
	t.Setenv("SORTIE_SSH_KEY", key)
	_, keyErr := FileKeyPubAndErr()
	for name, err := range map[string]error{
		"FileKeyPubAndErr": keyErr,
	} {
		if err == nil {
			t.Fatalf("%s(missing key) = nil, want error", name)
		}
		if strings.Contains(err.Error(), home) || strings.Contains(err.Error(), key) {
			t.Errorf("%s leaks raw key path %q: %v", name, key, err)
		}
		if !strings.Contains(err.Error(), "~/.ssh/id_ed25519") {
			t.Errorf("%s lost collapsed path: %v", name, err)
		}
		// RedactFSErr renders ErrNotExist as "no such file", dropping the
		// typed errno: pin that exact text, so unredacted (raw ".../no
		// such file" path text) or over-redacted (bare "key unusable")
		// output fails here instead of passing the no-leak checks.
		if want := "a cloud VM: ~/.ssh/id_ed25519: no such file; "; !strings.Contains(err.Error(), want) {
			t.Errorf("%s(missing key) = %v, want redacted reason %q", name, err, want)
		}
	}
	// auth() reasons must collapse too.
	if _, _, err := authFor(t.Context(), "tailcat"); err == nil || strings.Contains(err.Error(), home) {
		t.Errorf("authFor(tailcat) leaks home: %v", err)
	}
}
