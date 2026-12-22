package github

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// The release cache holds binaries update/launch execute, so the dirs
// FetchRelease creates are 0700 (like the session store): no other local
// user can list or traverse the tree.
func TestFetchReleaseCacheDirsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix modes")
	}
	binaryContent := []byte("fake-self-binary")
	tag := "v2.0.0"
	srv := releaseServer(t, Self, tag, binaryContent, sha256Hex(binaryContent), nil, nil)
	c := tlsTestClient(srv, "")
	cache := t.TempDir()
	rel, err := c.LatestRelease(context.Background(), Self.Repo)
	if err != nil {
		t.Fatalf("LatestRelease = %v", err)
	}
	if _, _, _, err := c.FetchRelease(context.Background(), Self, cache, rel); err != nil {
		t.Fatalf("FetchRelease = %v", err)
	}
	for _, relDir := range []string{
		filepath.Join(cache, "releases"),
		filepath.Join(cache, "releases", "maci0"),
		filepath.Join(cache, "releases", "maci0", "sortie"),
		filepath.Join(cache, "releases", "maci0", "sortie", tag),
	} {
		fi, err := os.Stat(relDir)
		if err != nil {
			t.Fatalf("stat %s: %v", relDir, err)
		}
		if perm := fi.Mode().Perm(); perm&0o077 != 0 {
			t.Errorf("%s mode = %#o, want no group/other bits (0700)", relDir, perm)
		}
	}
}
