package backend

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// A failed kill-session or log removal must name the session or path and
// the cause, not hand back a bare tmux/OS error the operator cannot place.
func TestAgyReleaseErrorsNameTheOperation(t *testing.T) {
	s := &session.Session{ID: "1207-150000"}
	a := agy{}
	dir := t.TempDir()
	script := "#!/bin/sh\ncase \"$1\" in\n  has-session) exit 0 ;;\n  kill-session) echo 'boom' >&2; exit 1 ;;\nesac\nexit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	err := a.Release(context.Background(), s)
	if err == nil || !strings.Contains(err.Error(), "kill tmux session sortie-1207-150000") || !strings.Contains(err.Error(), "exit status 1") {
		t.Fatalf("Release kill error = %v, want the session and cause", err)
	}

	// Log removal: a non-empty directory at the log path makes os.Remove fail.
	stubTmux(t, 1) // has-session exits 1: absent, so only the removal runs
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	if err := os.MkdirAll(agyLogPath(s), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyLogPath(s), "keep"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err = a.Release(context.Background(), s)
	if err == nil || !strings.Contains(err.Error(), "remove agy log") || !strings.Contains(err.Error(), "1207-150000.log") {
		t.Fatalf("Release log-removal error = %v, want the log path and cause", err)
	}
}
