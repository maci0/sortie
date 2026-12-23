package vm

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/maci0/sortie/internal/retry"
)

// useAgent serves handle as the only source of keys: SSH_AUTH_SOCK names it and there is no key file.
func useAgent(t *testing.T, handle func(net.Conn)) {
	t.Helper()
	dir, err := os.MkdirTemp(os.TempDir(), "sa") // short: socket paths cap near 108 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ln, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer conn.Close(); handle(conn) }()
		}
	}()
	t.Setenv("SORTIE_SSH_KEY", filepath.Join(t.TempDir(), "no-such-key"))
	t.Setenv("SSH_AUTH_SOCK", ln.Addr().String())
}

// clientKey reads the key sshtest accepts, before useAgent hides it.
func clientKey(t *testing.T) any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".ssh", "id_ed25519"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.ParseRawPrivateKey(b)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// A dial retries for longer than one agent request may take, so the agent must still sign afterwards.
func TestAgentSignsAfterIdling(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keys := agent.NewKeyring()
	if err := keys.Add(agent.AddedKey{PrivateKey: key}); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		conn, served := net.Pipe()
		defer served.Close()
		defer conn.Close()
		go func() { _ = agent.ServeAgent(keys, served) }()
		signers, err := agent.NewClient(agentConn{conn}).Signers()
		if err != nil || len(signers) != 1 {
			t.Fatalf("list keys = %d, %v", len(signers), err)
		}
		time.Sleep(2 * agentTimeout)
		if _, err := signers[0].Sign(rand.Reader, []byte("session")); err != nil {
			t.Errorf("sign after the agent idled: %v", err)
		}
	})
}

// More agent keys than the server lets a client try is a rejection, which no retry changes.
func TestTooManyAgentKeysFailsFast(t *testing.T) {
	srv, s := setup(t)
	keys := agent.NewKeyring()
	for range 20 {
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if err := keys.Add(agent.AddedKey{PrivateKey: key}); err != nil {
			t.Fatal(err)
		}
	}
	useAgent(t, func(c net.Conn) { _ = agent.ServeAgent(keys, c) })
	setVar(t, &DialRetry, retry.Policy{Attempts: 3, Base: time.Millisecond})
	if _, err := Dial(t.Context(), s); err == nil || !strings.Contains(err.Error(), "SSH keys rejected") {
		t.Errorf("Dial = %v, want keys rejected", err)
	}
	if n := srv.Conns(); n != 1 {
		t.Errorf("%d attempts, want 1", n)
	}
}

type refusingAgent struct {
	agent.Agent
	asked *atomic.Int32
}

func (a refusingAgent) Sign(ssh.PublicKey, []byte) (*ssh.Signature, error) {
	a.asked.Add(1)
	return nil, errors.New("declined")
}

// An agent that will not sign (a declined prompt, an untouched hardware key) is asked once.
func TestAgentRefusalIsNotRetried(t *testing.T) {
	_, s := setup(t)
	keys := agent.NewKeyring()
	if err := keys.Add(agent.AddedKey{PrivateKey: clientKey(t)}); err != nil {
		t.Fatal(err)
	}
	var asked atomic.Int32
	useAgent(t, func(c net.Conn) { _ = agent.ServeAgent(refusingAgent{keys, &asked}, c) })
	setVar(t, &DialRetry, retry.Policy{Attempts: 3, Base: time.Millisecond})
	if _, err := Dial(t.Context(), s); err == nil || !strings.Contains(err.Error(), "ssh-agent did not sign") {
		t.Errorf("Dial = %v, want the agent named", err)
	}
	if n := asked.Load(); n != 1 {
		t.Errorf("asked %d times, want 1", n)
	}
}

// An agent that accepts but never answers must not outlast ctx.
func TestDialCancelsHungAgent(t *testing.T) {
	_, s := setup(t)
	useAgent(t, func(c net.Conn) { _, _ = io.Copy(io.Discard, c) })
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Probe(ctx, s)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Probe = %v, want the deadline", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Probe waited for the agent")
	}
}

// A certificate is no authorized_keys entry, so a new machine gets the first plain key of the agent.
func TestUsablePubKeySkipsAgentCertificates(t *testing.T) {
	setup(t)
	key := clientKey(t)
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cert := &ssh.Certificate{Key: signer.PublicKey(), CertType: ssh.UserCert, ValidPrincipals: []string{"tester"}, ValidBefore: ssh.CertTimeInfinity}
	if err := cert.SignCert(rand.Reader, testSigner(t)); err != nil {
		t.Fatal(err)
	}
	keys := agent.NewKeyring()
	if err := keys.Add(agent.AddedKey{PrivateKey: key, Certificate: cert}); err != nil {
		t.Fatal(err)
	}
	useAgent(t, func(c net.Conn) { _ = agent.ServeAgent(keys, c) })
	if pub, err := UsablePubKey(t.Context()); err == nil || !strings.Contains(err.Error(), "certificates") {
		t.Errorf("only a certificate: %q, %v", pub, err)
	}
	if err := keys.Add(agent.AddedKey{PrivateKey: key}); err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	if pub, err := UsablePubKey(t.Context()); err != nil || pub != want {
		t.Errorf("UsablePubKey = %q, %v, want %q", pub, err, want)
	}
}
