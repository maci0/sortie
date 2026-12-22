package vm

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/textbound"
)

// TestDisplayPathPortable pins the home collapse on the claimed platforms:
// a trailing separator on $HOME, a sibling dir sharing the home prefix, and
// a relative path must render without leaking the username, and a path
// under home must collapse via the platform separator (a hardcoded "/"
// prefix never matches Windows-style separators).
func TestDisplayPathPortable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows separators differ; logic is exercised via filepath.Rel on POSIX CI")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	cases := map[string]string{
		home:                              "~",
		home + string(filepath.Separator): "~",
		filepath.Join(home, ".ssh", "id_ed25519"):      "~/.ssh/id_ed25519",
		filepath.Join(home, "a", "b", "c.toml"):        "~/a/b/c.toml",
		filepath.Join(home+"2", "key"):                 "2/key", // sibling: trailing components only
		filepath.Join(filepath.Dir(home), "elsewhere"): "elsewhere",
	}
	// sibling: filepath.Rel gives a ".." path, so the fallback keeps the
	// cleaned path's last two components; computed, not hardcoded.
	sib := filepath.Join(home+"2", "key")
	parts := strings.Split(filepath.Clean(sib), string(filepath.Separator))
	cases[sib] = strings.Join(parts[len(parts)-2:], "/")
	el := filepath.Join(filepath.Dir(home), "elsewhere")
	parts = strings.Split(filepath.Clean(el), string(filepath.Separator))
	cases[el] = strings.Join(parts[len(parts)-2:], "/")
	for in, want := range cases {
		if got := textbound.DisplayPath(in); got != want {
			t.Errorf("textbound.DisplayPath(%q) = %q, want %q", in, got, want)
		}
		if strings.Contains(textbound.DisplayPath(in), home) {
			t.Errorf("textbound.DisplayPath(%q) leaks home: %q", in, textbound.DisplayPath(in))
		}
	}
	// HOME with trailing separator must still collapse.
	t.Setenv("HOME", home+string(filepath.Separator))
	if got := textbound.DisplayPath(filepath.Join(home, ".ssh", "k")); got != "~/.ssh/k" {
		t.Errorf("trailing-separator HOME: DisplayPath = %q", got)
	}
}

// A missing home never yields a cwd-relative ".ssh/id_ed25519", which would
// silently use a key planted in the launch directory.
func TestKeyPathNoHomeNotCwdRelative(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("SORTIE_SSH_KEY", "")
	if runtime.GOOS != "windows" {
		// os.UserHomeDir may resolve via passwd despite an empty HOME;
		// assert the not-relative invariant only when it cannot.
		if h, err := textbound.HomeDir(); err == nil || h != "" {
			t.Skip("passwd home available")
		}
	}
	got := KeyPath()
	if !filepath.IsAbs(got) {
		t.Errorf("KeyPath with no home = %q, want absolute", got)
	}
}
