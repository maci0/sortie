package vm

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/maci0/sortie/internal/retry"
)

// A host key that known_hosts rules out is no unreachable machine: one attempt, reported as such.
func TestRejectedHostKeyFailsFast(t *testing.T) {
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherType, err := ssh.NewPublicKey(&ec.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(addr, recorded string) string{
		"revoked": func(_, recorded string) string {
			_, key, _ := strings.Cut(strings.TrimSpace(recorded), " ")
			return recorded + "\n@revoked * " + key + "\n"
		},
		"recorded type not offered": func(addr, _ string) string {
			return knownhosts.Line([]string{addr}, otherType) + "\n"
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv, s := setup(t)
			setVar(t, &DialRetry, retry.Policy{Attempts: 3, Base: time.Millisecond})
			path := filepath.Join(os.Getenv("HOME"), ".ssh", "known_hosts")
			recorded, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(edit(srv.Addr, string(recorded))), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Dial(t.Context(), s); !errors.Is(err, errHostKey) {
				t.Errorf("Dial = %v, want errHostKey", err)
			}
			if n := srv.Conns(); n != 1 {
				t.Errorf("%d attempts, want 1", n)
			}
		})
	}
}
