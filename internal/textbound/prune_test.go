package textbound

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeAged(t *testing.T, dir, name string, age time.Duration) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if age != 0 {
		mt := time.Now().Add(-age)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func TestPruneStaleTempsRemovesOldMatchingOnly(t *testing.T) {
	dir := t.TempDir()
	old := writeAged(t, dir, "sortie-20261207-000001-abc.bundle", 2*time.Hour)
	fresh := writeAged(t, dir, "sortie-20261207-000002-def.bundle", 0)
	other := writeAged(t, dir, "keep.bundle", 2*time.Hour)
	notTemp := writeAged(t, dir, "sortie-20261207-000001-abc.bundle.keep", 2*time.Hour)
	mkdir := filepath.Join(dir, "sortie-dir.bundle")
	if err := os.Mkdir(mkdir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(mkdir, time.Now().Add(-2*time.Hour), time.Now().Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "sortie-link.bundle")
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	PruneStaleTemps(dir, "sortie-*.bundle", time.Hour)
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("old matching temp kept: stat err = %v", err)
	}
	for _, p := range []string{fresh, other, notTemp, mkdir} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("kept file %s removed: %v", p, err)
		}
	}
	if _, err := os.Lstat(link); err != nil {
		t.Errorf("symlink (not a regular file) removed: %v", err)
	}
}

func TestPruneStaleTempsMissingDirNoPanic(t *testing.T) {
	PruneStaleTemps(filepath.Join(t.TempDir(), "absent"), "sortie-*.bundle", time.Hour)
}

func TestPruneStaleTempsAtUsesInjectedInstant(t *testing.T) {
	dir := t.TempDir()
	p := writeAged(t, dir, "sortie-aged.bundle", 2*time.Hour)
	PruneStaleTempsAt(dir, "sortie-*.bundle", time.Hour, time.Now().Add(-3*time.Hour))
	if _, err := os.Stat(p); err != nil {
		t.Errorf("kept file pruned under injected instant: %v", err)
	}
	PruneStaleTempsAt(dir, "sortie-*.bundle", time.Hour, time.Now())
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Errorf("stale file kept under injected instant: %v", err)
	}
}
