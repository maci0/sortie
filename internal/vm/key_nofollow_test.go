package vm

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestReadCappedKeyRefusesSymlink pins the no-follow guard: a symlinked
// key path must not substitute a planted target for the operator's key.
func TestReadCappedKeyRefusesSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation needs privilege on Windows")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("planted-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "id_ed25519")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readCappedKey(link); err == nil {
		t.Fatal("symlinked key: want error")
	}
	// A directory key path is refused too (not a regular file).
	if _, err := readCappedKey(dir); err == nil {
		t.Fatal("directory key: want error")
	}
}
