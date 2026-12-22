package vm

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestFileKeyPubAndErr(t *testing.T) {
	// Missing file: cloud dial would fail with this same error, so doctor/prepare say it now.
	t.Setenv("SORTIE_SSH_KEY", filepath.Join(t.TempDir(), "no-such-key"))
	if _, err := FileKeyPubAndErr(); err == nil || !strings.Contains(err.Error(), "cloud VM") {
		t.Errorf("FileKeyPubAndErr(missing) = %v, want cloud-VM guidance", err)
	}
	// Passphrase-protected key: ParsePrivateKey refuses it, and an agent holding it
	// does not help a cloud VM (authFor offers the file only), so still a failure.
	_, sk, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := ssh.MarshalPrivateKeyWithPassphrase(sk, "", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	protected := filepath.Join(t.TempDir(), "id_protected")
	if err := os.WriteFile(protected, pem.EncodeToMemory(enc), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SORTIE_SSH_KEY", protected)
	if _, err := FileKeyPubAndErr(); err == nil {
		t.Error("FileKeyPubAndErr(passphrase-protected) succeeded, want error")
	}
	// Unencrypted key file: passes (the agent-only test covers HasUsableKey via agent).
	plain, err := ssh.MarshalPrivateKey(sk, "")
	if err != nil {
		t.Fatal(err)
	}
	unprotected := filepath.Join(t.TempDir(), "id_plain")
	if err := os.WriteFile(unprotected, pem.EncodeToMemory(plain), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SORTIE_SSH_KEY", unprotected)
	if _, err := FileKeyPubAndErr(); err != nil {
		t.Errorf("FileKeyPubAndErr(unencrypted) = %v, want nil", err)
	}
	// FileKeyPubAndErr derives the authorized line from the private key alone,
	// never the sibling .pub, so a stale/mismatched .pub cannot make the VM
	// authorize a different key than the client offers.
	pub, err := FileKeyPubAndErr()
	if err != nil {
		t.Fatalf("FileKeyPubAndErr = %v", err)
	}
	sp, err := ssh.NewPublicKey(sk.Public())
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sp))); pub != want {
		t.Errorf("FileKeyPubAndErr = %q, want %q", pub, want)
	}
	// Missing key: same cloud guidance, collapsed path, no raw home leak shape.
	t.Setenv("SORTIE_SSH_KEY", filepath.Join(t.TempDir(), "no-such-key"))
	if _, err := FileKeyPubAndErr(); err == nil || !strings.Contains(err.Error(), "cloud VM") {
		t.Errorf("FileKeyPubAndErr(missing) = %v, want cloud-VM guidance", err)
	}
}
