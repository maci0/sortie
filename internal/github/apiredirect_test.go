package github

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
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

// GitHub answers a request for a renamed repo with a redirect to repeat. net/http turns a redirected
// POST or DELETE into a GET on 301 and 302, which read as a deleted key while the key stayed.
func TestAPIRedirectKeepsMethodAndBody(t *testing.T) {
	for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect} {
		var got []string
		c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if rest, ok := strings.CutPrefix(r.URL.Path, "/repos/o/old/"); ok {
				http.Redirect(w, r, "/repositories/1/"+rest, status)
				return
			}
			body, _ := io.ReadAll(r.Body)
			got = append(got, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+r.Header.Get("Content-Type")+" "+string(body)))
			_, _ = w.Write([]byte(`{"id":7}`))
		}))
		if err := c.DeleteDeployKey(t.Context(), "o/old", 7); err != nil {
			t.Errorf("%d: DeleteDeployKey: %v", status, err)
		}
		var out struct{ ID int64 }
		if err := c.api(t.Context(), http.MethodPost, "/repos/o/old/keys", map[string]string{"title": "t"}, &out); err != nil || out.ID != 7 {
			t.Errorf("%d: POST = %+v, %v", status, out, err)
		}
		want := []string{"DELETE /repositories/1/keys/7", `POST /repositories/1/keys application/json {"title":"t"}`}
		if !slices.Equal(got, want) {
			t.Errorf("%d: server saw %q, want %q", status, got, want)
		}
	}
}
