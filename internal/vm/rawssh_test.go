package vm

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"testing"

	"golang.org/x/crypto/ssh"
)

// rawSSHClient returns a client connection to an in-process SSH server.
// handle runs the server side after the handshake; nil answers every global
// request, so keepalives keep cycling until the client closes.
func rawSSHClient(t *testing.T, handle func(reqs <-chan *ssh.Request)) *ssh.Client {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, key, _ := ed25519.GenerateKey(rand.Reader)
		signer, err := ssh.NewSignerFromKey(key)
		if err != nil {
			return
		}
		cfg := &ssh.ServerConfig{NoClientAuth: true}
		cfg.AddHostKey(signer)
		_, _, reqs, err := ssh.NewServerConn(conn, cfg)
		if err != nil {
			return
		}
		if handle == nil {
			for req := range reqs {
				_ = req.Reply(true, nil)
			}
			return
		}
		handle(reqs)
	}()
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	cc, _, _, err := ssh.NewClientConn(conn, "test", &ssh.ClientConfig{
		User:            "t",
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return ssh.NewClient(cc, nil, nil)
}

// serveOnce serves one SSH connection, giving handle its channels, and returns the client's end.
func serveOnce(t *testing.T, handle func(<-chan ssh.NewChannel)) net.Conn {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(testSigner(t))
	go func() {
		server, err := ln.Accept()
		if err != nil {
			return
		}
		defer server.Close()
		_, chans, reqs, err := ssh.NewServerConn(server, cfg)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(reqs)
		handle(chans)
	}()
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return conn
}
