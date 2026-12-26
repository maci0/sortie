//go:build unix

package backend

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// agyLogTail must refuse symlinks and non-regular files (such as FIFOs)
// without hanging on open, regardless of file size.
func TestAgyLogTailRefusesSymlinkAndFIFO(t *testing.T) {
	agyCacheDir(t)
	s := &session.Session{ID: "20260701-000001"}
	logPath := agyLogPath(s)

	victim := filepath.Join(t.TempDir(), "victim.log")
	if err := os.WriteFile(victim, []byte("RESOURCE_EXHAUSTED\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, logPath); err != nil {
		t.Fatal(err)
	}
	if _, err := agyLogTail(s); err == nil {
		t.Fatal("agyLogTail followed symlink")
	}

	if err := os.Remove(logPath); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(logPath, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := agyLogTail(s); err == nil {
		t.Fatal("agyLogTail accepted FIFO")
	}
}

// trustAgyWorkspace must not hang if settings.json (or its symlink target) is a FIFO.
func TestTrustAgyWorkspaceRefusesFIFO(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	settingsPath := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settingsPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(settingsPath, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := trustAgyWorkspace(t.Context(), "/new"); err == nil {
		t.Fatal("trustAgyWorkspace accepted FIFO")
	}
}
