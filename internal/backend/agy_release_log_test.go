package backend

import (
	"context"
	"os"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// A failed Release (broken tmux) must keep the agy log: Status classifies
// Refused/Failed from it, and the caller keeps the session for a retry.
func TestAgyReleaseFailureKeepsLog(t *testing.T) {
	s := &session.Session{ID: "1207-150000"}
	a := agy{}
	stubTmux(t, 2) // broken tmux: has-session exits 2
	agyCacheDir(t)
	if err := os.WriteFile(agyLogPath(s), []byte("RESOURCE_EXHAUSTED\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.Release(context.Background(), s); err == nil {
		t.Fatal("Release with broken tmux succeeded, want error")
	}
	if _, err := os.Stat(agyLogPath(s)); err != nil {
		t.Errorf("failed Release deleted the agy log (%v)", err)
	}
}
