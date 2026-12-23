package vm

import (
	"context"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// TestDialViaAgentOnlyKey proves the agent path end to end: with no usable key file, auth()
// hands signing to the ssh-agent, whose connection must stay open through the handshake.
// Closing it once the signers are snapshotted makes them fail with "use of closed network
// connection", so agent-only logins never authenticate.
func TestDialViaAgentOnlyKey(t *testing.T) {
	_, s := setup(t) // sshtest wrote the test client key under HOME/.ssh/id_ed25519

	// Serve the same private key through an in-process agent on a unix socket.
	keyPEM, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".ssh", "id_ed25519"))
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(keyPEM)
	if block == nil {
		t.Fatal("test client key is not PEM")
	}
	priv, err := ssh.ParseRawPrivateKey(keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	kr := agent.NewKeyring()
	if err := kr.Add(agent.AddedKey{PrivateKey: priv}); err != nil {
		t.Fatal(err)
	}
	// Unix socket paths cap near 108 bytes, which t.TempDir() can exceed. A unique short
	// directory under os.TempDir() keeps concurrent runs from colliding and a killed run's
	// stale socket from failing this one.
	sockDir, err := os.MkdirTemp(os.TempDir(), "sa")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sock := filepath.Join(sockDir, "s")
	ln, err := net.Listen("unix", sock)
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
			go func() {
				_ = agent.ServeAgent(kr, conn)
				_ = conn.Close()
			}()
		}
	}()

	// No usable key file: auth must come from the agent alone.
	t.Setenv("SORTIE_SSH_KEY", filepath.Join(t.TempDir(), "no-such-key"))
	t.Setenv("SSH_AUTH_SOCK", sock)
	if err := HasUsableKey(t.Context()); err != nil {
		t.Fatalf("HasUsableKey via agent: %v", err)
	}
	v, err := Dial(context.Background(), Conn{ID: "t", Transport: transportSSH, Addr: s.Addr, User: "tester"})
	if err != nil {
		t.Fatalf("Dial via agent-only key: %v", err)
	}
	defer v.Close()
	if out, err := v.OutputCtx(context.Background(), "echo ok"); err != nil || out != "ok" {
		t.Errorf("Output via agent-only key = %q, %v", out, err)
	}
}
