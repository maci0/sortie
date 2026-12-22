package github

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Stale release tags must not accumulate: after fetching the current tag
// only keepCacheTags tag dirs per repo survive.
func TestFetchLatestPrunesStaleCacheTags(t *testing.T) {
	content := []byte("fake-binary")
	tag := "v2.0.0"
	binName := Gauntlet.Binary(tag)
	srv := releaseServer(t, Gauntlet, tag, content, sha256Hex(content), nil, nil)
	c := tlsTestClient(srv, "")
	cache := t.TempDir()
	repoDir := filepath.Join(cache, "releases", "maci0/gauntlet")
	// Pre-seed four stale tags with increasing mtimes (oldest first).
	for i, old := range []string{"v0.1.0", "v0.2.0", "v0.3.0", "v0.4.0"} {
		d := filepath.Join(repoDir, old)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "bin"), []byte("stale"), 0o644); err != nil {
			t.Fatal(err)
		}
		mt := time.Unix(1_700_000_000+int64(i)*3600, 0)
		if err := os.Chtimes(d, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, _, err := c.FetchLatest(context.Background(), Gauntlet, cache); err != nil {
		t.Fatalf("FetchLatest = %v", err)
	}
	if _, err := os.Stat(filepath.Join(repoDir, tag, binName)); err != nil {
		t.Errorf("current tag pruned: %v", err)
	}
	for _, gone := range []string{"v0.1.0", "v0.2.0", "v0.3.0"} {
		if _, err := os.Stat(filepath.Join(repoDir, gone)); !os.IsNotExist(err) {
			t.Errorf("stale tag %s kept (stat err = %v), want pruned", gone, err)
		}
	}
	if _, err := os.Stat(filepath.Join(repoDir, "v0.4.0")); err != nil {
		t.Errorf("newest other tag pruned: %v", err)
	}
}

// A cached version is in use again once fetched, however old its download is.
func TestFetchRefreshesCachedVersion(t *testing.T) {
	content := []byte("fake-binary")
	const tag = "v2.0.0"
	srv := releaseServer(t, Gauntlet, tag, content, sha256Hex(content), nil, nil)
	c := tlsTestClient(srv, "")
	cache := t.TempDir()
	path, _, _, err := c.FetchLatest(t.Context(), Gauntlet, cache)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * releaseInUse)
	if err := os.Chtimes(filepath.Dir(path), old, old); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := c.FetchLatest(t.Context(), Gauntlet, cache); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Dir(path)); err != nil || time.Since(fi.ModTime()) > releaseInUse {
		t.Errorf("cached version still looks unused: %v, %v", fi.ModTime(), err)
	}
}
