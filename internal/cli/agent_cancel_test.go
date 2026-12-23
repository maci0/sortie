package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/maci0/sortie/internal/session"
)

// serveAgent answers SSH_AUTH_SOCK with handle, the only source of keys, and puts sortie-provider-fake on PATH.
func serveAgent(t *testing.T, handle func(net.Conn)) (home string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SORTIE_SSH_KEY", filepath.Join(home, "no-such-key"))
	t.Chdir(t.TempDir())
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "sortie-provider-fake"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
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
	t.Setenv("SSH_AUTH_SOCK", ln.Addr().String())
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer conn.Close(); handle(conn) }()
		}
	}()
	return home
}

// Ctrl-C must end the preflight while an ssh-agent accepts connections but never answers.
func TestInterruptEndsHungAgentCheck(t *testing.T) {
	for name, args := range map[string][]string{
		"doctor":       {"doctor", "--backend=ssh", "--host=127.0.0.1:1", "--profile=shell"},
		"run ssh":      {"run", "--backend=ssh", "--host=127.0.0.1:1", "--dry-run", "shell"},
		"run provider": {"run", "--backend=provider", "--provider=fake", "--dry-run", "shell"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			stop := make(chan struct{})
			defer close(stop)
			home := serveAgent(t, func(conn net.Conn) {
				_, _ = io.ReadFull(conn, make([]byte, 1))
				cancel() // the command now waits for the answer
				<-stop
			})
			var out, errOut bytes.Buffer
			app := &App{Out: &out, Err: &errOut, Store: session.Store{Dir: filepath.Join(home, "state")}}
			code := make(chan int, 1)
			go func() { code <- app.exit(ctx, app.dispatch(ctx, args), nil) }()
			select {
			case got := <-code:
				if got != 130 {
					t.Errorf("exit %d, want 130\n%s%s", got, &out, &errOut)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("still waiting for the agent 10 s after the interrupt")
			}
			if ctx.Err() == nil {
				t.Error("the agent was never asked")
			}
		})
	}
}

// A new machine authorizes no certificate, so doctor must refuse the agent that a provider launch refuses.
func TestDoctorProviderRefusesCertificateOnlyAgent(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	cert := &ssh.Certificate{Key: sshPub, CertType: ssh.UserCert, ValidPrincipals: []string{"tester"}, ValidBefore: ssh.CertTimeInfinity}
	if err := cert.SignCert(rand.Reader, signer); err != nil {
		t.Fatal(err)
	}
	keys := agent.NewKeyring()
	if err := keys.Add(agent.AddedKey{PrivateKey: key, Certificate: cert}); err != nil {
		t.Fatal(err)
	}
	home := serveAgent(t, func(conn net.Conn) { _ = agent.ServeAgent(keys, conn) })
	backend := []string{"--backend=provider", "--provider=fake"}
	for name, args := range map[string][]string{
		"run":    append(append([]string{"run"}, backend...), "--dry-run", "shell"),
		"doctor": append(append([]string{"doctor"}, backend...), "--profile=shell"),
	} {
		var out bytes.Buffer
		app := &App{Out: &out, Err: &out, Store: session.Store{Dir: filepath.Join(home, "state")}}
		if code := app.exit(t.Context(), app.dispatch(t.Context(), args), nil); code != 1 || !strings.Contains(out.String(), "only certificates") {
			t.Errorf("%s = exit %d, want the certificates refused\n%s", name, code, &out)
		}
	}
}
