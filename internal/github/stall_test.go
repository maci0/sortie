package github

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/retry"
)

func shrinkAssetStall(t *testing.T, d time.Duration) {
	t.Helper()
	old := assetStall
	assetStall = d
	t.Cleanup(func() { assetStall = old })
}

// A download still moving outlives both the client's total timeout and the stall limit.
func TestSlowAssetDownloadOutlivesTimeouts(t *testing.T) {
	shrinkAssetStall(t, 2*time.Second)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for range 50 {
			_, _ = w.Write([]byte("x"))
			_ = http.NewResponseController(w).Flush()
			time.Sleep(50 * time.Millisecond)
		}
	}))
	defer srv.Close()
	c := tlsTestClient(srv, "")
	c.http.Timeout = 500 * time.Millisecond
	c.retryPolicy = &retry.Policy{Attempts: 1}
	sum, err := c.downloadTo(t.Context(), "https://github.com/x", filepath.Join(t.TempDir(), "f"))
	if err != nil || sum != sha256Hex([]byte(strings.Repeat("x", 50))) {
		t.Fatalf("downloadTo = %q, %v", sum, err)
	}
}

func TestStalledAssetDownloadRetriesThenTimesOut(t *testing.T) {
	shrinkAssetStall(t, 100*time.Millisecond)
	hits := make(chan struct{}, 10)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits <- struct{}{}
		// Without a length, the end of this handler could complete the body while the client closes.
		w.Header().Set("Content-Length", "2")
		_, _ = w.Write([]byte("x"))
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	c := tlsTestClient(srv, "")
	c.retryPolicy = &retry.Policy{Attempts: 2}
	_, err := c.downloadTo(t.Context(), "https://github.com/x", filepath.Join(t.TempDir(), "f"))
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("attempts = %d, want 2", len(hits))
	}
}
