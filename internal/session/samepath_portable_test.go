package session

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/textbound"
)

// Resolve matches a session whose stored Dir is the real directory when git
// reports the toplevel through a symlinked prefix (/tmp -> /private/tmp on
// macOS, a linked ~/Projects on either claimed platform). Byte/NFC equality
// alone misses it.
func TestResolveThroughSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink test needs POSIX symlinks")
	}
	st := Store{Dir: t.TempDir()}
	real := filepath.Join(t.TempDir(), "realrepo")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(filepath.Dir(real), "linkrepo")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	t0 := time.Now()
	if err := st.Save(&Session{ID: NewID(t0), Backend: "ssh", Dir: real, Created: t0}); err != nil {
		t.Fatal(err)
	}
	s, err := st.Resolve("", link)
	if err != nil || s.Dir != real {
		t.Errorf("Resolve through symlink = %v, %v; want dir %q", s, err, real)
	}
	if !samePath(real, link) || !samePath(link, real) {
		t.Error("samePath must equate symlinked spellings both ways")
	}
	other := filepath.Join(filepath.Dir(real), "otherrepo")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if samePath(real, other) {
		t.Error("samePath equated two distinct directories")
	}
}

// A case-only spelling difference folds only when the filesystem resolves
// it (macOS default APFS): on a case-sensitive filesystem the
// differently-cased path does not exist, and folding would equate two repos.
func TestSamePathCaseFoldOnlyOnCaseInsensitiveFS(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("case semantics differ on Windows; claimed platforms are Linux/macOS")
	}
	base := t.TempDir()
	lower := filepath.Join(base, "proj")
	if err := os.MkdirAll(lower, 0o755); err != nil {
		t.Fatal(err)
	}
	upper := filepath.Join(base, "Proj")
	// Capability probe: does this filesystem resolve Proj to proj?
	_, statErr := os.Stat(upper)
	caseInsensitive := statErr == nil
	got := samePath(lower, upper)
	if caseInsensitive && !got {
		t.Error("samePath must fold case on a case-insensitive filesystem")
	}
	if !caseInsensitive && got {
		t.Error("samePath folded case on a case-sensitive filesystem")
	}
	// A sibling that differs by more than case never matches.
	if samePath(lower, filepath.Join(base, "proj2")) {
		t.Error("samePath equated proj and proj2")
	}
	if strings.Contains(upper, "Proj") && samePath("/r/café", "/r/cafex") {
		t.Error("samePath equated different repos")
	}
}

// Two gone paths differing only by case are never equated on a
// case-sensitive filesystem, even when their lowercase form exists as a
// third directory (a ToLower(na) probe would match gone PROJ/Proj whenever
// proj exists).
func TestSamePathGonePathsNeverCaseFold(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("case semantics differ on Windows; claimed platforms are Linux/macOS")
	}
	base, err := os.MkdirTemp("", "aaaaaaaa*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	if err := os.MkdirAll(filepath.Join(base, "proj"), 0o755); err != nil {
		t.Fatal(err)
	}
	goneUpper := filepath.Join(base, "PROJ")
	goneNamed := filepath.Join(base, "Proj")
	if _, err := os.Stat(goneNamed); err == nil {
		t.Skip("case-insensitive filesystem: gone spellings resolve")
	}
	if samePath(goneUpper, goneNamed) {
		t.Errorf("samePath equated two gone case-distinct paths on case-sensitive FS: %q vs %q", goneUpper, goneNamed)
	}
}

// With no home directory the store falls back under the temp dir, never to
// a cwd-relative ".local".
func TestDefaultStoreNoHomeNotCwdRelative(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	// os.UserHomeDir may still resolve via passwd; only assert when it cannot.
	if _, err := textbound.HomeDir(); err == nil {
		t.Skip("passwd home available; empty-HOME fallback not exercised")
	}
	dir := DefaultStore().Dir
	if !filepath.IsAbs(dir) {
		t.Errorf("DefaultStore with no home = %q, want absolute", dir)
	}
	if strings.HasPrefix(dir, ".local") {
		t.Errorf("DefaultStore with no home = %q, must not be cwd-relative", dir)
	}
}
