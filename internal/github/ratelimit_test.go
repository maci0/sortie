package github

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/retry"
)

// A 403 that asks to wait is retried; any other 403 is final.
func TestRateLimited403Retries(t *testing.T) {
	for _, tc := range []struct {
		header, value string
		want          int
	}{{"X-RateLimit-Remaining", "0", 3}, {"Retry-After", "0", 3}, {"X-RateLimit-Remaining", "9", 1}} {
		calls := 0
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls++
			w.Header().Set(tc.header, tc.value)
			w.WriteHeader(http.StatusForbidden)
		}))
		c := tlsTestClient(srv, "tok")
		c.retryPolicy = &retry.Policy{Attempts: 3}
		if _, err := c.LatestRelease(t.Context(), "o/r"); err == nil || calls != tc.want {
			t.Errorf("%s: %s made %d calls, want %d (%v)", tc.header, tc.value, calls, tc.want, err)
		}
		srv.Close()
	}
}

// A fleet fetches every pinned version before it uploads the first, and other processes share the cache.
func TestPruneKeepsRecentlyFetchedVersions(t *testing.T) {
	root := t.TempDir()
	mkdir := func(tag string) {
		t.Helper()
		if err := os.Mkdir(filepath.Join(root, tag), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	mkdir("v0.1.0")
	old := time.Now().Add(-2 * releaseInUse)
	if err := os.Chtimes(filepath.Join(root, "v0.1.0"), old, old); err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"v1.0.0", "v2.0.0", "v3.0.0"} {
		mkdir(tag)
		pruneReleaseCache(root, tag)
	}
	for tag, want := range map[string]bool{"v0.1.0": false, "v1.0.0": true, "v2.0.0": true, "v3.0.0": true} {
		if _, err := os.Stat(filepath.Join(root, tag)); (err == nil) != want {
			t.Errorf("%s kept = %v, want %v", tag, err == nil, want)
		}
	}
}
