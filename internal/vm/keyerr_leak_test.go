package vm

import (
	"crypto/ed25519"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// Every key-path failure rendering (doctor output is shareable bug-report
// text) collapses $HOME to ~/, including via %w-wrapped os errors
// (privacy_paths_test.go): neither FileKeyPubAndErr's wrapped *PathError nor
// knownHosts' mismatch branch may carry the raw path.
func TestKeyAndKnownHostsErrorsCollapseHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SSH_AUTH_SOCK", "")
	key := filepath.Join(home, ".ssh", "id_ed25519")
	t.Setenv("SORTIE_SSH_KEY", key)
	for name, err := range map[string]error{
		"FileKeyPubAndErr": func() error { _, e := FileKeyPubAndErr(); return e }(),
		"HasUsableKey":     HasUsableKey(t.Context()),
	} {
		if err == nil {
			t.Fatalf("%s(missing key) = nil, want error", name)
		}
		if strings.Contains(err.Error(), home) {
			t.Errorf("%s leaks raw home path: %v", name, err)
		}
		if !strings.Contains(err.Error(), "~/.ssh/id_ed25519") {
			t.Errorf("%s lost collapsed path: %v", name, err)
		}
	}
}

func TestKnownHostsMismatchCollapsesHome(t *testing.T) {
	_, s := setup(t)
	home := os.Getenv("HOME")
	cb, _, err := knownHosts(s.Addr)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := ssh.NewPublicKey(ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)).Public())
	if err != nil {
		t.Fatal(err)
	}
	if err := cb(s.Addr, &net.TCPAddr{}, pub); err == nil {
		t.Fatal("callback accepted stranger key")
	} else if strings.Contains(err.Error(), home) || !strings.Contains(err.Error(), "~/.ssh/known_hosts") {
		t.Errorf("knownHosts mismatch = %v, want collapsed ~/.ssh/known_hosts, no raw %q", err, home)
	}
}
