package sshtest

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/ssh"
)

// TestSignalKilledCommandReports255 pins exit-status 255, as sshd sends, for
// a command that reported no status: exec.ExitError.ExitCode() is -1 there,
// and converting it to the wire's uint32 field reported 4294967295, which no
// shell produces and sortie's client refuses to exit with.
func TestSignalKilledCommandReports255(t *testing.T) {
	clientHome, serverHome := t.TempDir(), t.TempDir()
	s := Start(t, clientHome, serverHome)

	key, err := os.ReadFile(filepath.Join(clientHome, ".ssh", "id_ed25519"))
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	client, err := ssh.Dial("tcp", s.Addr, &ssh.ClientConfig{
		User:            "t",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	sess, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	err = sess.Run("kill -9 $$")
	var exit *ssh.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("run a signal-killed command: err = %v, want *ssh.ExitError", err)
	}
	if got := exit.ExitStatus(); got != 255 {
		t.Errorf("exit status = %d, want 255", got)
	}
}
