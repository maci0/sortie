package github

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPruneReleaseCacheKeepsTwoNewest(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	now := time.Now().Add(-2 * releaseInUse)
	tags := []string{"v1", "v2", "v3", "v4"}
	for i, tag := range tags {
		dir := filepath.Join(root, tag)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "bin"), []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
		mt := now.Add(time.Duration(i) * time.Hour)
		if err := os.Chtimes(dir, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	// A regular file in the repo dir is not a version dir; leave it alone.
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	pruneReleaseCache(root, "v4")
	for _, gone := range []string{"v1", "v2"} {
		if _, err := os.Stat(filepath.Join(root, gone)); !os.IsNotExist(err) {
			t.Errorf("%s still present (err=%v), want pruned", gone, err)
		}
	}
	for _, kept := range []string{"v3", "v4", "notes.txt"} {
		if _, err := os.Stat(filepath.Join(root, kept)); err != nil {
			t.Errorf("%s pruned, want kept: %v", kept, err)
		}
	}
}
