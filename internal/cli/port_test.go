package cli

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/maci0/sortie/internal/session"
)

// forwardingServer accepts SSH connections that only open direct-tcpip channels, and sends each one.
func forwardingServer(t *testing.T) (addr string, conns <-chan *ssh.ServerConn) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SORTIE_SSH_KEY", "")
	t.Setenv("SSH_AUTH_SOCK", "")
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(key, "test")
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	host, port, _ := net.SplitHostPort(listener.Addr().String())
	if err := os.Mkdir(filepath.Join(home, ".ssh"), 0700); err != nil {
		t.Fatal(err)
	}
	copyTestWrite(t, filepath.Join(home, ".ssh", "id_ed25519"), string(pem.EncodeToMemory(block)), 0600)
	copyTestWrite(t, filepath.Join(home, ".ssh", "known_hosts"), fmt.Sprintf("[%s]:%s %s", host, port, ssh.MarshalAuthorizedKey(signer.PublicKey())), 0600)
	config := &ssh.ServerConfig{PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, nil }}
	config.AddHostKey(signer)
	accepted := make(chan *ssh.ServerConn, 4)
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			conn, channels, requests, err := ssh.NewServerConn(c, config)
			if err != nil {
				c.Close()
				continue
			}
			go ssh.DiscardRequests(requests)
			go func() {
				for channel := range channels {
					go forwardChannel(channel)
				}
			}()
			accepted <- conn
		}
	}()
	return listener.Addr().String(), accepted
}

func forwardChannel(channel ssh.NewChannel) {
	var target struct {
		Host       string
		Port       uint32
		OriginHost string
		OriginPort uint32
	}
	if channel.ChannelType() != "direct-tcpip" || ssh.Unmarshal(channel.ExtraData(), &target) != nil {
		_ = channel.Reject(ssh.UnknownChannelType, "direct-tcpip only")
		return
	}
	service, err := net.Dial("tcp", net.JoinHostPort(target.Host, strconv.Itoa(int(target.Port))))
	if err != nil {
		_ = channel.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	defer service.Close()
	ch, requests, err := channel.Accept()
	if err != nil {
		return
	}
	defer ch.Close()
	go ssh.DiscardRequests(requests)
	go func() {
		_, _ = io.Copy(service, ch)
		_ = service.(*net.TCPConn).CloseWrite()
	}()
	_, _ = io.Copy(ch, service)
}

func TestPortForwardsAndReconnects(t *testing.T) {
	addr, conns := forwardingServer(t)
	service, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	go func() {
		for {
			c, err := service.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				n, _ := io.Copy(io.Discard, c) // answers after the client's half-close
				fmt.Fprintf(c, "read %d", n)
			}()
		}
	}()
	free, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	local := free.Addr().String()
	free.Close()

	reconnects := make(chan time.Duration, 4)
	a := &App{Err: io.Discard, Sleep: func(ctx context.Context, d time.Duration) error { reconnects <- d; return ctx.Err() }}
	s := &session.Session{ID: "1207-150000", Backend: "ssh", Transport: session.TransportSSH, Addr: addr, User: "tester"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.forwardPort(ctx, s, local, service.Addr().String(), false) }()
	server := func() *ssh.ServerConn {
		t.Helper()
		select {
		case conn := <-conns:
			return conn
		case err := <-done:
			t.Fatalf("forward ended: %v", err)
		case <-time.After(10 * time.Second):
			t.Fatal("no SSH connection")
		}
		return nil
	}
	dial := func() *net.TCPConn {
		t.Helper()
		c, err := net.Dial("tcp4", local)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		return c.(*net.TCPConn)
	}
	roundTrip := func() {
		t.Helper()
		const size = 3 << 20 // beyond the SSH channel window
		c := dial()
		if _, err := io.Copy(c, strings.NewReader(strings.Repeat("x", size))); err != nil {
			t.Fatal(err)
		}
		if err := c.CloseWrite(); err != nil {
			t.Fatal(err)
		}
		if got, err := io.ReadAll(c); err != nil || string(got) != fmt.Sprintf("read %d", size) {
			t.Fatalf("reply = %q, %v", got, err)
		}
	}

	first := server()
	roundTrip()
	open := dial()
	if _, err := open.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	first.Close()
	if _, err := io.ReadAll(open); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("stream survived its SSH connection")
	}
	server()
	if d := <-reconnects; d != time.Second {
		t.Fatalf("first reconnect waited %s", d)
	}
	roundTrip()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled forward: %v", err)
	}
	if c, err := net.Dial("tcp4", local); err == nil {
		c.Close()
		t.Fatal("local port still open after cancellation")
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// Connection pools and load tests against a forwarded database or model server open many connections at once.
func TestPortServesManyConnections(t *testing.T) {
	addr, _ := forwardingServer(t)
	service, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	go func() {
		for {
			c, err := service.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	for _, tc := range []struct{ limit, open, served int }{{portConns, 64, 64}, {2, 3, 2}} {
		old := portConns
		portConns = tc.limit
		free, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		local := free.Addr().String()
		free.Close()
		ready, warnings := make(chan struct{}, 1), &strings.Builder{}
		a := &App{Err: writerFunc(func(p []byte) (int, error) {
			if strings.Contains(string(p), "->") {
				ready <- struct{}{}
			}
			return warnings.Write(p)
		})}
		s := &session.Session{ID: "1207-150000", Backend: "ssh", Transport: session.TransportSSH, Addr: addr, User: "tester"}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- a.forwardPort(ctx, s, local, service.Addr().String(), false) }()
		select {
		case <-ready:
		case err := <-done:
			t.Fatalf("forward ended: %v", err)
		}
		served := 0
		for range tc.open { // each stays open
			c, err := net.Dial("tcp4", local)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(20 * time.Second))
			b := []byte("x")
			_, _ = c.Write(b)
			if _, err := io.ReadFull(c, b); err == nil {
				served++
			} else if errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatal("a connection got neither an answer nor an end")
			}
		}
		cancel()
		<-done
		portConns = old
		if served != tc.served {
			t.Errorf("limit %d: %d of %d connections served, want %d", tc.limit, served, tc.open, tc.served)
		}
		if refused := strings.Contains(warnings.String(), "refused a connection"); refused != (tc.served < tc.open) {
			t.Errorf("limit %d: stderr = %q", tc.limit, warnings.String())
		}
	}
}
