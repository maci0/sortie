// Package sshtest runs an in-process SSH server for tests: it accepts one client key and runs each exec
// request with bash -c in a given home directory, like a real server's login shell. It also forwards
// connections, like ssh -L.
package sshtest

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"golang.org/x/crypto/ssh"
)

// Server is a running test server.
type Server struct {
	Addr string // 127.0.0.1:port
	Home string // HOME for the commands it runs
	// MaxSessions limits the open sessions of one connection, as in sshd_config. Zero means no limit.
	MaxSessions atomic.Int64
	refused     atomic.Int64
	conns       atomic.Int64
	mu          sync.Mutex
	cmds        []string
}

// Conns reports accepted SSH connections so far, to pin dial counts (one
// probe must not become two dials).
func (s *Server) Conns() int64 { return s.conns.Load() }

// Refused reports the sessions refused over MaxSessions so far.
func (s *Server) Refused() int64 { return s.refused.Load() }

// Commands returns every exec command line received so far, in arrival order.
func (s *Server) Commands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.cmds...)
}

// Start serves until the test ends. The client key it accepts is written to clientHome/.ssh/id_ed25519
// and the server's host key to clientHome/.ssh/known_hosts. A second server for the same clientHome
// accepts the same key.
func Start(t *testing.T, clientHome, serverHome string) *Server {
	t.Helper()
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostKey, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Addr: ln.Addr().String(), Home: serverHome}

	sshDir := filepath.Join(clientHome, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	authorized := clientKey(t, filepath.Join(sshDir, "id_ed25519"))
	host, port, _ := net.SplitHostPort(s.Addr)
	line := "[" + host + "]:" + port + " " + string(ssh.MarshalAuthorizedKey(hostKey.PublicKey()))
	known, err := os.OpenFile(filepath.Join(sshDir, "known_hosts"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := known.WriteString(line); err != nil {
		t.Fatal(err)
	}
	if err := known.Close(); err != nil {
		t.Fatal(err)
	}

	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if string(key.Marshal()) == string(authorized.Marshal()) {
				return nil, nil
			}
			return nil, errors.New("unknown key")
		},
	}
	cfg.AddHostKey(hostKey)
	var wg sync.WaitGroup
	t.Cleanup(func() { ln.Close(); wg.Wait() })
	wg.Go(func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			s.conns.Add(1)
			wg.Go(func() { s.serve(conn, cfg) })
		}
	})
	return s
}

// clientKey returns the public half of the private key at path, which it creates if missing.
func clientKey(t *testing.T, path string) ssh.PublicKey {
	t.Helper()
	if b, err := os.ReadFile(path); err == nil {
		if signer, err := ssh.ParsePrivateKey(b); err == nil {
			return signer.PublicKey()
		}
	}
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(private, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return signer.PublicKey()
}

func (s *Server) serve(conn net.Conn, cfg *ssh.ServerConfig) {
	defer conn.Close()
	_, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs) // answers keepalives with false, which still counts as alive
	// done closes on client disconnect so session kill watchers reap children
	// promptly (per-channel reqs does not close fast enough on hangup).
	done := make(chan struct{})
	var wg sync.WaitGroup
	var acceptWg sync.WaitGroup
	var open atomic.Int64
	acceptWg.Go(func() {
		for nc := range chans {
			if nc.ChannelType() != "session" {
				wg.Go(func() { Forward(nc) })
				continue
			}
			if limit := s.MaxSessions.Load(); limit > 0 && open.Load() >= limit {
				s.refused.Add(1)
				_ = nc.Reject(ssh.ConnectionFailed, "open failed") // as sshd words it
				continue
			}
			ch, creqs, err := nc.Accept()
			if err != nil {
				continue
			}
			open.Add(1)
			wg.Go(func() { defer open.Add(-1); s.session(ch, creqs, done) })
		}
		close(done)
	})
	acceptWg.Wait()
	wg.Wait()
}

// Forward serves a direct-tcpip channel and rejects any other.
func Forward(nc ssh.NewChannel) {
	var target struct {
		Host       string
		Port       uint32
		OriginHost string
		OriginPort uint32
	}
	if nc.ChannelType() != "direct-tcpip" || ssh.Unmarshal(nc.ExtraData(), &target) != nil {
		_ = nc.Reject(ssh.UnknownChannelType, "unknown channel type")
		return
	}
	service, err := net.Dial("tcp", net.JoinHostPort(target.Host, strconv.Itoa(int(target.Port))))
	if err != nil {
		_ = nc.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	defer service.Close()
	ch, requests, err := nc.Accept()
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

// session handles exec requests. It accepts a PTY request but runs the command on pipes, with SSH_TTY set.
func (s *Server) session(ch ssh.Channel, reqs <-chan *ssh.Request, hangup <-chan struct{}) {
	defer ch.Close()
	env := []string{"HOME=" + s.Home, "PATH=" + os.Getenv("PATH"), "SHELL=/bin/bash"}
	for req := range reqs {
		if req.Type == "pty-req" {
			env = append(env, "SSH_TTY=none")
			_ = req.Reply(true, nil)
			continue
		}
		if req.Type != "exec" || len(req.Payload) < 4 {
			_ = req.Reply(false, nil)
			continue
		}
		cmdline := string(req.Payload[4:])
		s.mu.Lock()
		s.cmds = append(s.cmds, cmdline)
		s.mu.Unlock()
		_ = req.Reply(true, nil)
		cmd := exec.Command("bash", "-c", cmdline)
		cmd.Dir = s.Home
		cmd.Env = env
		cmd.Stdout, cmd.Stderr = ch, ch.Stderr()
		stdin, err := cmd.StdinPipe() // Wait would wait for the end of cmd.Stdin, unlike sshd
		setPgid(cmd)
		// Kill child's process group on hangup (reaps grandchildren holding stdout/stderr);
		// killMu serializes kill against cmd.Wait to prevent PID-reuse kills.
		var killMu sync.Mutex
		reaped := false
		killTree := func() {
			killMu.Lock()
			defer killMu.Unlock()
			if reaped || cmd.Process == nil {
				return
			}
			if err := killGroup(cmd.Process.Pid); err != nil {
				_ = cmd.Process.Kill()
			}
		}
		status := uint32(0)
		if err == nil {
			err = cmd.Start()
		}
		if err == nil {
			go func() {
				_, _ = io.Copy(stdin, ch)
				_ = stdin.Close()
			}()
			done := make(chan struct{})
			var wg sync.WaitGroup
			wg.Go(func() {
				select {
				case <-reqs:
					_ = ch.Close()
					killTree()
				case <-hangup:
					// Close first so the stdout/stderr copies fail at once;
					// a copy goroutine blocked writing to a dead channel
					// would pin Wait forever even after the kill.
					_ = ch.Close()
					killTree()
				case <-done:
				}
			})
			err = cmd.Wait()
			killMu.Lock()
			reaped = true
			killMu.Unlock()
			close(done)
			wg.Wait()
		}
		if err != nil {
			// Map negative/out-of-range exit codes (signal kill or Windows) to 255 like sshd.
			status = 255
			if ee, ok := errors.AsType[*exec.ExitError](err); ok {
				if code := ee.ExitCode(); code >= 0 && code <= 255 {
					status = uint32(code)
				}
			}
		}
		_, _ = ch.SendRequest("exit-status", false, binary.BigEndian.AppendUint32(nil, status))
		return
	}
}
