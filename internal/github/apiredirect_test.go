package github

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// api() carries the GitHub token: a redirect to a different host (or an
// https downgrade) must be refused before the token follows it. A
// same-host hop still works.
func TestAPIRedirectRefusedCrossHost(t *testing.T) {
	var leaked atomic.Bool
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Authorization"), "SECRET") {
			leaked.Store(true)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer evil.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r":
			http.Redirect(w, r, evil.URL+"/steal", http.StatusFound)
		case "/repos/o/r2":
			http.Redirect(w, r, "/repos/o/r2/final", http.StatusFound)
		case "/repos/o/r2/final":
			w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	old := apiBase
	apiBase = srv.URL
	defer func() { apiBase = old }()

	c := New("SECRET")
	var out struct {
		OK bool `json:"ok"`
	}
	if err := c.api(context.Background(), "GET", "/repos/o/r", nil, &out); err == nil {
		t.Error("api() followed a cross-host redirect carrying the token")
	}
	if leaked.Load() {
		t.Error("token reached the foreign host")
	}
	// Same-host hop: allowed.
	if err := c.api(context.Background(), "GET", "/repos/o/r2", nil, &out); err != nil || !out.OK {
		t.Errorf("api() same-host redirect err=%v ok=%v, want the final body", err, out.OK)
	}
}
