//go:build unix

package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

// doctor reads the sibling .pub only for a warning, so a FIFO there must not make it wait for a writer.
func TestDoctorIgnoresFIFOPublicKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SSH_AUTH_SOCK", "")
	t.Chdir(t.TempDir())
	key := filepath.Join(home, "id_ed25519")
	t.Setenv("SORTIE_SSH_KEY", key)
	priv, _, err := newDeployKey("1207-150000")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, priv, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(key+".pub", 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	out := &bytes.Buffer{}
	app := &App{Out: out, Err: &bytes.Buffer{}, Store: session.Store{Dir: filepath.Join(home, "state")}}
	done := make(chan error, 1)
	go func() { done <- app.doctor(t.Context(), []string{"--backend=grok", "--profile=shell"}) }()
	select {
	case <-done: // other checks fail here
	case <-time.After(10 * time.Second):
		t.Error("doctor blocked on a FIFO")
		// Opening the write end releases the reader.
		if fd, err := syscall.Open(key+".pub", syscall.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = syscall.Close(fd)
		}
		<-done
	}
	if !strings.Contains(out.String(), "ok    public key (derived from") {
		t.Errorf("doctor lacks the derived key line:\n%s", out)
	}
}
