package backend

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// A long agy log must not be read whole on every Status poll: the tail
// window bounds the read and keeps the refusal markers.
func TestAgyLogTailBoundsRead(t *testing.T) {
	agyCacheDir(t)
	id := "20260701-000000"
	pad := bytes.Repeat([]byte("x"), (1<<20)+4096)
	log := append(append([]byte{}, pad...), []byte("\nRESOURCE_EXHAUSTED refused\n")...)
	if err := os.WriteFile(agyLogPath(&session.Session{ID: id}), log, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := agyLogTail(&session.Session{ID: id})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > maxAgyLogBytes {
		t.Fatalf("tail = %d bytes, want <= %d", len(got), maxAgyLogBytes)
	}
	if !bytes.Contains(got, []byte("RESOURCE_EXHAUSTED")) {
		t.Fatal("tail lost the refusal marker at the end of the log")
	}
	// Short log reads whole.
	if err := os.WriteFile(agyLogPath(&session.Session{ID: "short1"}), []byte("Failed to send message\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = agyLogTail(&session.Session{ID: "short1"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "Failed to send message") {
		t.Fatalf("short tail = %q", got)
	}
	// Missing log errors (Status maps it to Unknown) and redacts $HOME.
	if _, err := agyLogTail(&session.Session{ID: "missing1"}); err == nil {
		t.Fatal("missing log: want error")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", "")
	stubTmux(t, 0)
	if st, err := (agy{}).StatusErr(context.Background(), &session.Session{ID: "missing1"}); st != Unknown || err == nil || strings.Contains(err.Error(), home) {
		t.Errorf("StatusErr(missing log) = %q, %v; want Unknown without raw HOME %q", st, err, home)
	}
}
