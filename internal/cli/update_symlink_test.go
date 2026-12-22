package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A planted symlink at dst (or .prev) in the install dir fails closed before
// any rename/link, leaving dst, the victim target, and .prev untouched. os.Link
// follows a symlinked dst to its target inode, so the victim would silently
// become the rollback copy.
func TestReplaceFileRefusesSymlinkDst(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("self-update refuses Windows before the symlink check")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.WriteFile(src, []byte("new-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(dir, "victim")
	if err := os.WriteFile(victim, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "dst")
	if err := os.Symlink(victim, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := replaceFileAt(t.Context(), src, dst, time.Time{}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlinked dst: err = %v, want symlink refusal", err)
	}
	if b, err := os.ReadFile(victim); err != nil || string(b) != "precious" {
		t.Errorf("victim = %q, %v; want untouched", b, err)
	}
	if li, err := os.Lstat(dst); err != nil || li.Mode()&os.ModeSymlink == 0 {
		t.Errorf("dst after refusal: mode %v err %v, want still the symlink", li.Mode(), err)
	}
	if _, err := os.Lstat(dst + ".prev"); !os.IsNotExist(err) {
		t.Errorf(".prev after refusal: err %v, want absent", err)
	}

	// Regular dst, symlinked .prev: refused too (the link step removes
	// .prev first; following it would alias the victim).
	dst2 := filepath.Join(dir, "dst2")
	if err := os.WriteFile(dst2, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, dst2+".prev"); err != nil {
		t.Fatal(err)
	}
	if _, err := replaceFileAt(t.Context(), src, dst2, time.Time{}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlinked .prev: err = %v, want symlink refusal", err)
	}
	if b, err := os.ReadFile(dst2); err != nil || string(b) != "old" {
		t.Errorf("dst2 = %q, %v; want untouched", b, err)
	}
	if b, err := os.ReadFile(victim); err != nil || string(b) != "precious" {
		t.Errorf("victim = %q, %v; want untouched", b, err)
	}
}
