package github

import (
	"context"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// LatestRelease + FetchRelease must share one releases/latest fetch:
// update checks the tag and downloads from the same document, hitting the
// API once.
func TestLatestReleaseThenFetchReleaseFetchesOnce(t *testing.T) {
	binaryContent := []byte("fake-self-binary")
	sum := sha256Hex(binaryContent)
	tag := "v2.0.0"
	var latestHits atomic.Int32
	srv := releaseServer(t, Self, tag, binaryContent, sum, func(*http.Request) { latestHits.Add(1) }, nil)
	c := tlsTestClient(srv, "")
	cache := t.TempDir()
	rel, err := c.LatestRelease(context.Background(), Self.Repo)
	if err != nil {
		t.Fatalf("LatestRelease = %v", err)
	}
	if rel.Tag != tag {
		t.Fatalf("LatestRelease tag = %q, want %q", rel.Tag, tag)
	}
	path, gotTag, gotSum, err := c.FetchRelease(context.Background(), Self, cache, rel)
	if err != nil {
		t.Fatalf("FetchRelease = %v", err)
	}
	if gotTag != tag || gotSum != sum {
		t.Errorf("FetchRelease tag/sum = %q/%q, want %q/%q", gotTag, gotSum, tag, sum)
	}
	if want := filepath.Join(cache, "releases", "maci0/sortie", tag, Self.Binary(tag)); path != want {
		t.Errorf("path = %q, want %q", path, want)
	}
	if n := latestHits.Load(); n != 1 {
		t.Errorf("releases/latest hits = %d, want 1 (LatestRelease + FetchRelease share the fetch)", n)
	}
}

// An empty Release (no document fetched) must fail without network
// guessing: the asset names derive from its empty tag.
func TestFetchReleaseEmptyReleaseFails(t *testing.T) {
	c := New("")
	if _, _, _, err := c.FetchRelease(context.Background(), Self, t.TempDir(), Release{}); err == nil {
		t.Error("FetchRelease(empty Release) succeeded, want lacks-assets error")
	}
}
