package vm

import (
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

type fakeTunnel struct{ closed atomic.Bool }

func (f *fakeTunnel) Close() error { f.closed.Store(true); return nil }

// TestKeepaliveCloseReleasesTunnel pins the keepalive teardown: repeated
// unanswered keepalives run the full Close (SSH + tunnel), not a bare ssh.Close
// that would leave the WireGuard tunnel up. The caller's later Close (attach's
// lost-connection path) must not panic on a closed channel.
func TestKeepaliveCloseReleasesTunnel(t *testing.T) {
	// Hold the connection open without answering global requests
	// (ssh.DiscardRequests would answer them).
	sshClient := rawSSHClient(t, func(<-chan *ssh.Request) { time.Sleep(10 * time.Second) })
	tun := &fakeTunnel{}
	v := &VM{tc: tun, ssh: sshClient, done: make(chan struct{})}
	oldEvery, oldMisses := keepaliveEvery, keepaliveMisses
	keepaliveEvery, keepaliveMisses = 20*time.Millisecond, 2
	defer func() { keepaliveEvery, keepaliveMisses = oldEvery, oldMisses }()
	go v.keepalive(keepaliveEvery, keepaliveMisses)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if tun.closed.Load() {
			v.Close()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	v.Close()
	t.Fatal("tunnel not released after keepalive misses")
}
