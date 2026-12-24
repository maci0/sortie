package github

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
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

// GitHub names a secondary rate limit in the message, and Retry-After can be missing. Its docs ask for
// a wait of at least a minute then. Taken as final, one ended the wait for a machine already starting.
func TestSecondaryRateLimitWithoutHeadersRetries(t *testing.T) {
	calls := 0
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.Header().Set("X-RateLimit-Remaining", "4000")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again."}`))
	}))
	var waits []time.Duration
	c.retryPolicy = &retry.Policy{Attempts: 2, Base: time.Second, Sleep: func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}}
	if _, err := c.SortieRefMessage(t.Context(), "o/r", "sortie-abc"); err == nil || retry.IsPermanent(err) {
		t.Errorf("secondary rate limit = %v, want an error the poll retries", err)
	}
	if calls != 2 || !slices.Equal(waits, []time.Duration{time.Minute}) {
		t.Errorf("%d calls with waits %v, want 2 with one of 1m", calls, waits)
	}
}

// The wait GitHub asks for must survive the cap of the policy that production uses. Requests during a
// limit prolong it.
func TestRateLimitWaitIsNotCutShort(t *testing.T) {
	for _, tc := range []struct{ name, retryAfter, message string }{
		{"header", "60", "slow down"},
		{"message", "", "You have exceeded a secondary rate limit."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.retryAfter != "" {
					w.Header().Set("Retry-After", tc.retryAfter)
				}
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"message":"` + tc.message + `"}`))
			}))
			var waits []time.Duration
			c.retryPolicy = nil
			c.WithSleep(func(_ context.Context, d time.Duration) error {
				waits = append(waits, d)
				return nil
			})
			if _, err := c.RepoPrivate(t.Context(), "o/r"); err == nil {
				t.Fatal("a rate limit that never ends = nil error")
			}
			if len(waits) == 0 || slices.Min(waits) < time.Minute {
				t.Errorf("waits = %v, want at least a minute each", waits)
			}
		})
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

// GitHub refuses a request over a limit before it takes effect. A fleet's launches reached the limit on creating
// keys, and each one over it failed and was rolled back.
func TestCreateRetriesOnlyAfterRateLimit(t *testing.T) {
	for _, tc := range []struct{ status, posts int }{{http.StatusTooManyRequests, 2}, {http.StatusServiceUnavailable, 1}} {
		posts := 0
		c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte("[]"))
				return
			}
			if posts++; posts == 1 {
				w.WriteHeader(tc.status)
				return
			}
			_, _ = w.Write([]byte(`{"id":7}`))
		}))
		c.retryPolicy = &retry.Policy{Attempts: 3}
		id, err := c.AddDeployKey(t.Context(), "o/r", "sortie x", "ssh-ed25519 AAAA")
		if posts != tc.posts || (err == nil) != (tc.posts == 2) || err == nil && id != 7 {
			t.Errorf("%d: id %d, %v after %d creations, want %d", tc.status, id, err, posts, tc.posts)
		}
	}
}
