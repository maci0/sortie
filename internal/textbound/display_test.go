package textbound

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Shareable path rendering never leaks a username-bearing home directory:
// $HOME paths become ~/..., others keep only trailing components.
func TestDisplayPathCollapsesHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cases := map[string]string{
		filepath.Join(home, ".ssh", "id_ed25519"):         "~/.ssh/id_ed25519",
		filepath.Join(home, ".ssh", "id_ed25519.pub"):     "~/.ssh/id_ed25519.pub",
		filepath.Join(home, ".microagent", "config.toml"): "~/.microagent/config.toml",
		home:                     "~",
		"/keys/id_ed25519":       "keys/id_ed25519",
		"/somewhere/custom.toml": "somewhere/custom.toml",
		"relative.toml":          "relative.toml",
		filepath.Join(home, ".sortie", "1207-163522", "microagent.toml"): "~/.sortie/1207-163522/microagent.toml",
	}
	for in, want := range cases {
		if got := DisplayPath(in); got != want {
			t.Errorf("DisplayPath(%q) = %q, want %q", in, got, want)
		}
		if strings.Contains(DisplayPath(in), home) {
			t.Errorf("DisplayPath(%q) leaks home %q: %q", in, home, DisplayPath(in))
		}
	}
	// HOME is a tempdir here, so /home/username is not under it: only the
	// trailing two components survive, dropping the username-bearing
	// "home" component.
	if got := DisplayPath("/home/username/.ssh/id_ed25519"); got != ".ssh/id_ed25519" {
		t.Errorf("DisplayPath(non-home) = %q, want trailing components only %q", got, ".ssh/id_ed25519")
	}
}

// TestRedactFSErr pins path stripping for wrapped os errors.
func TestRedactFSErr(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	_, err := os.ReadFile(filepath.Join(home, ".ssh", "id_ed25519.pub"))
	if err == nil {
		t.Fatal("ReadFile(missing) succeeded")
	}
	got := RedactFSErr(err)
	if strings.Contains(got.Error(), home) {
		t.Errorf("RedactFSErr leaks home: %v", got)
	}
	if got.Error() != "no such file" {
		t.Errorf("RedactFSErr = %q, want %q", got.Error(), "no such file")
	}
	perm := &os.PathError{Op: "open", Path: filepath.Join(home, "secret"), Err: errors.New("permission denied")}
	if got := RedactFSErr(perm); strings.Contains(got.Error(), home) || !strings.Contains(got.Error(), "permission denied") {
		t.Errorf("RedactFSErr(perm) = %v, want errno text without path", got)
	}
}
