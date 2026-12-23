package sshtest

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// TestHangupKillsGrandchild pins the group kill: a command that backgrounds
// a grandchild inheriting stdout, then blocks reading stdin, must not pin
// the session goroutine (and Wait) after the client hangs up. Killing only
// bash leaves the grandchild holding the channel pipes, so Wait blocks
// until it exits on its own. The subtest's cleanup is that Wait, which the
// client's own return does not show.
func TestHangupKillsGrandchild(t *testing.T) {
	var hungUp time.Time
	t.Run("hangup", func(t *testing.T) { hungUp = hangUp(t) })
	if d := time.Since(hungUp); d > 10*time.Second {
		t.Errorf("the server's session outlived the hangup by %v (grandchild pinning Wait)", d)
	}
}

// hangUp disconnects from a session with a running grandchild and returns when it did.
func hangUp(t *testing.T) time.Time {
	clientHome := t.TempDir()
	serverHome := t.TempDir()
	s := Start(t, clientHome, serverHome)

	key, err := os.ReadFile(filepath.Join(clientHome, ".ssh", "id_ed25519"))
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	nc, err := net.Dial("tcp", s.Addr)
	if err != nil {
		t.Fatal(err)
	}
	conn, chans, reqs, err := ssh.NewClientConn(nc, s.Addr, &ssh.ClientConfig{
		User:            "t",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatal(err)
	}
	client := ssh.NewClient(conn, chans, reqs)
	sess, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	// Grandchild inherits stdout (the channel) and sleeps; bash then
	// blocks on stdin so the session stays open until hangup.
	done := make(chan error, 1)
	go func() { done <- sess.Run("sleep 30 & cat") }()

	// Give the command time to spawn the grandchild and block.
	time.Sleep(300 * time.Millisecond)
	// Hang up: close the whole client connection.
	hungUp := time.Now()
	_ = client.Close()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the client's session did not return after hangup")
	}
	return hungUp
}
