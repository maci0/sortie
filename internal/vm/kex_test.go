package vm

import (
	"testing"

	"golang.org/x/crypto/ssh"
)

// PQ-first negotiation: the hybrid ML-KEM exchange must lead, and every
// classical library default must stay offered so existing peers connect.
func TestSSHKeyExchangesPQFirst(t *testing.T) {
	if len(sshKeyExchanges) == 0 || sshKeyExchanges[0] != ssh.KeyExchangeMLKEM768X25519 {
		t.Fatalf("sshKeyExchanges = %v, want ML-KEM hybrid first", sshKeyExchanges)
	}
	supported := map[string]bool{}
	for _, k := range ssh.SupportedAlgorithms().KeyExchanges {
		supported[k] = true
	}
	for _, k := range sshKeyExchanges {
		if !supported[k] {
			t.Errorf("sshKeyExchanges offers unsupported/unknown %q", k)
		}
	}
	for _, k := range []string{ssh.KeyExchangeCurve25519, ssh.KeyExchangeECDHP256, ssh.KeyExchangeDH14SHA256, ssh.KeyExchangeDHGEXSHA256} {
		found := false
		for _, got := range sshKeyExchanges {
			if got == k {
				found = true
			}
		}
		if !found {
			t.Errorf("sshKeyExchanges dropped classical fallback %q", k)
		}
	}
}
