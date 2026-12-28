package vm

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/maci0/sortie/internal/sshtest"
)

func TestPinnedHostKey(t *testing.T) {
	client, server := t.TempDir(), t.TempDir()
	t.Setenv("HOME", client)
	t.Setenv("SORTIE_SSH_KEY", "")
	t.Setenv("SSH_AUTH_SOCK", "")
	srv := sshtest.Start(t, client, server)

	khPath := filepath.Join(client, ".ssh", "known_hosts")
	khBytes, err := os.ReadFile(khPath)
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(string(khBytes))
	if len(fields) < 3 {
		t.Fatalf("unexpected known_hosts line: %q", string(khBytes))
	}
	hostKey := fields[1] + " " + fields[2]

	// No known_hosts: pinned HostKey must work without it.
	if err := os.Remove(khPath); err != nil {
		t.Fatal(err)
	}

	c := Conn{ID: "t", Transport: transportSSH, Addr: srv.Addr, User: "tester", HostKey: hostKey}
	v, err := Probe(context.Background(), c)
	if err != nil {
		t.Fatalf("Probe with matching pinned HostKey failed: %v", err)
	}
	if out, err := v.OutputCtx(context.Background(), "echo pinned-ok"); err != nil || out != "pinned-ok" {
		t.Errorf("Output = %q, %v; want pinned-ok", out, err)
	}
	v.Close()

	// Mismatched pinned key must fail permanently with errHostKey.
	otherPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherSSH, err := ssh.NewPublicKey(otherPub)
	if err != nil {
		t.Fatal(err)
	}
	c.HostKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(otherSSH)))
	if _, err := Probe(context.Background(), c); !errors.Is(err, errHostKey) {
		t.Errorf("Probe with wrong pinned HostKey err = %v, want errHostKey", err)
	}
}

func TestUsablePubKeyFromFile(t *testing.T) {
	client, server := t.TempDir(), t.TempDir()
	t.Setenv("HOME", client)
	t.Setenv("SORTIE_SSH_KEY", "")
	t.Setenv("SSH_AUTH_SOCK", "")
	_ = sshtest.Start(t, client, server)

	pub, err := UsablePubKey(t.Context())
	if err != nil {
		t.Fatalf("UsablePubKey: %v", err)
	}
	parts := strings.Fields(pub)
	if len(parts) != 2 || parts[0] != ssh.KeyAlgoED25519 {
		t.Errorf("UsablePubKey = %q, want two-field ssh-ed25519 key", pub)
	}
}

func TestKnownHostsCertAuthorityAlgos(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caKey, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	line := "@cert-authority 127.0.0.1:22 " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(caKey))) + "\n"
	content := line + line
	khPath := filepath.Join(sshDir, "known_hosts")
	if err := os.WriteFile(khPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	_, algos, khBytes, err := knownHostsWithBytes("127.0.0.1:22")
	if err != nil {
		t.Fatalf("knownHostsWithBytes: %v", err)
	}
	if string(khBytes) != content {
		t.Fatalf("khBytes mismatch: got %d bytes, want %d", len(khBytes), len(content))
	}
	if len(algos) != 2*len(certAlgos) {
		t.Fatalf("algos len = %d, want %d (%v)", len(algos), 2*len(certAlgos), algos)
	}
}

func TestHostKeyErrorNamesTheCheckOnce(t *testing.T) {
	inner := fmt.Errorf("%w: box:22 is not in ~/.ssh/known_hosts", errHostKey)
	for _, err := range []error{
		hostKeyError{fmt.Errorf("ssh: handshake failed: %w", inner)},
		hostKeyError{errors.New("ssh: handshake failed: " + inner.Error())}, // as text, from the mux
	} {
		if err.Error() != inner.Error() || !errors.Is(err, errHostKey) {
			t.Errorf("error %q, want %q", err, inner)
		}
	}
}
