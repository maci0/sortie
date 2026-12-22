package cli

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// replaceFixture writes the update pair for replaceFileAt: src holds new-binary, dst old-binary.
func replaceFixture(t *testing.T) (src, dst string) {
	t.Helper()
	dir := t.TempDir()
	src, dst = filepath.Join(dir, "src"), filepath.Join(dir, "sortie")
	if err := os.WriteFile(src, []byte("new-binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	return src, dst
}

// TestReplaceFileKeepsPrevious pins docs/recovery.md's bad-release
// recovery: update keeps the replaced binary as dst+".prev" (replaced
// each update), so a bad release rolls back without a re-download. A
// failed replace leaves dst intact.
func TestReplaceFileKeepsPrevious(t *testing.T) {
	src, dst := replaceFixture(t)
	if kept, err := replaceFileAt(t.Context(), src, dst, time.Time{}); err != nil || !kept {
		t.Fatalf("replaceFile = kept %v, err %v; want kept=true, err=nil", kept, err)
	}
	if b, err := os.ReadFile(dst); err != nil || string(b) != "new-binary" {
		t.Fatalf("dst = %q, %v; want new-binary", b, err)
	}
	prev := dst + ".prev"
	b, err := os.ReadFile(prev)
	if err != nil {
		t.Fatalf("previous binary %s: %v", prev, err)
	}
	if string(b) != "old-binary" {
		t.Errorf("prev = %q, want old-binary", b)
	}
	// Second update: .prev holds the just-replaced binary, not the
	// original; retention is one generation.
	if err := os.WriteFile(src, []byte("newer-binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	if kept, err := replaceFileAt(t.Context(), src, dst, time.Time{}); err != nil || !kept {
		t.Fatalf("replaceFile (second) = kept %v, err %v; want kept=true, err=nil", kept, err)
	}
	if b, err := os.ReadFile(prev); err != nil || string(b) != "new-binary" {
		t.Errorf("prev after second update = %q, %v; want new-binary", b, err)
	}
}

// Re-running replaceFile with the same src bytes (double-invoked update, retry
// after a lost response) converges: dst stays installed and .prev keeps the
// pre-update binary. Without the same-bytes guard the rerun hard-links the
// just-installed binary over .prev, destroying the only rollback copy.
func TestReplaceFileRerunSameBinary(t *testing.T) {
	src, dst := replaceFixture(t)
	if _, err := replaceFileAt(t.Context(), src, dst, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := replaceFileAt(t.Context(), src, dst, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(dst); err != nil || string(b) != "new-binary" {
		t.Errorf("dst after rerun = %q, %v; want new-binary", b, err)
	}
	if b, err := os.ReadFile(dst + ".prev"); err != nil || string(b) != "old-binary" {
		t.Errorf("prev after same-src rerun = %q, %v; want old-binary (rerun must not clobber rollback copy)", b, err)
	}
}

// An unusable .prev fails closed.
func TestReplaceFilePrevFailureFailsClosed(t *testing.T) {
	src, dst := replaceFixture(t)
	prev := dst + ".prev"
	if err := os.Mkdir(prev, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prev, "keep"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := replaceFileAt(t.Context(), src, dst, time.Time{}); err == nil {
		t.Fatal("unusable prev succeeded, want fail-closed")
	}
	if b, err := os.ReadFile(dst); err != nil || string(b) != "old-binary" {
		t.Errorf("dst = %q, %v; want intact", b, err)
	}
}

// The logs dir both rm paths share is created 0700 under a missing store dir,
// and a pre-existing wider dir is tightened. Parent fsync is unobservable here.
func TestEnsureLogDir(t *testing.T) {
	store := filepath.Join(t.TempDir(), "state", "sortie")
	logDir := filepath.Join(store, "logs")
	if err := ensureLogDir(logDir); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(logDir)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Errorf("logs dir mode = %o, want 700", fi.Mode().Perm())
	}
	if err := os.Chmod(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ensureLogDir(logDir); err != nil {
		t.Fatal(err)
	}
	fi, _ = os.Stat(logDir)
	if fi.Mode().Perm() != 0o700 {
		t.Errorf("logs dir mode after widen = %o, want tightened 700", fi.Mode().Perm())
	}
}
