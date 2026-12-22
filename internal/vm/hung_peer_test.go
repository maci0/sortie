package vm

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func testSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A peer that never answers the channel open must not outlast ctx.
func TestRunCtxCancelsDuringSessionOpen(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(testSigner(t))
	go func() {
		server, err := ln.Accept()
		if err != nil {
			return
		}
		defer server.Close()
		if _, _, reqs, err := ssh.NewServerConn(server, cfg); err == nil {
			ssh.DiscardRequests(reqs)
		}
	}()
	client, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	v, err := handshake(t.Context(), client, "peer", nil, &ssh.ClientConfig{HostKeyCallback: ssh.InsecureIgnoreHostKey()})
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- v.RunCtx(ctx, "true", nil, nil, nil) }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("RunCtx = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("RunCtx ignored ctx")
	}
}

// An agent that lists keys but never signs (a hardware key awaiting a touch) must not outlast ctx.
func TestDialCancelsWaitingAgent(t *testing.T) {
	_, s := setup(t)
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
	key, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".ssh", "id_ed25519"))
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	signing := make(chan struct{})
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		if _, err := readAgentRequest(conn); err != nil {
			return
		}
		blob := signer.PublicKey().Marshal()
		reply := binary.BigEndian.AppendUint32([]byte{12}, 1) // SSH_AGENT_IDENTITIES_ANSWER, one key
		reply = append(binary.BigEndian.AppendUint32(reply, uint32(len(blob))), blob...)
		reply = binary.BigEndian.AppendUint32(reply, 0)
		if _, err := conn.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(reply))), reply...)); err != nil {
			return
		}
		if _, err := readAgentRequest(conn); err == nil {
			close(signing)
		}
		_, _ = io.Copy(io.Discard, conn)
	}()
	t.Setenv("SORTIE_SSH_KEY", filepath.Join(t.TempDir(), "no-such-key"))
	t.Setenv("SSH_AUTH_SOCK", ln.Addr().String())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Dial(ctx, s)
		done <- err
	}()
	<-signing
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Dial = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Dial waited for the agent")
	}
}

func readAgentRequest(r io.Reader) ([]byte, error) {
	var n [4]byte
	if _, err := io.ReadFull(r, n[:]); err != nil {
		return nil, err
	}
	b := make([]byte, binary.BigEndian.Uint32(n[:]))
	_, err := io.ReadFull(r, b)
	return b, err
}

func TestKnownHostsCertAuthority(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ca, host := testSigner(t), testSigner(t)
	const addr = "vm.example:22"
	if err := os.Mkdir(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	line := "# fleet\n@cert-authority " + knownhosts.Line([]string{"*.example"}, ca.PublicKey()) + "\n"
	if err := os.WriteFile(filepath.Join(home, ".ssh", "known_hosts"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	check, algos, err := knownHosts(addr)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(algos, ssh.CertAlgoED25519v01) || slices.Contains(algos, ssh.KeyAlgoED25519) {
		t.Errorf("algorithms = %v, want certificates only", algos)
	}
	cert := &ssh.Certificate{Key: host.PublicKey(), CertType: ssh.HostCert, ValidPrincipals: []string{"vm.example"}, ValidBefore: ssh.CertTimeInfinity}
	if err := cert.SignCert(rand.Reader, ca); err != nil {
		t.Fatal(err)
	}
	peer := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 22}
	if err := check(addr, peer, cert); err != nil {
		t.Errorf("host certificate refused: %v", err)
	}
	if err := cert.SignCert(rand.Reader, testSigner(t)); err != nil {
		t.Fatal(err)
	}
	if err := check(addr, peer, cert); err == nil {
		t.Error("certificate from an unknown authority accepted")
	}
}
