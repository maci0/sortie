package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/retry"
)

// fakeKeys is an in-memory GitHub deploy-keys store. dropFirst makes the first POST create
// the key and then drop the connection, simulating a lost response: the retry hazard.
type fakeKeys struct {
	keys      []deployKey
	posts     atomic.Int32
	dropFirst bool
}

func (f *fakeKeys) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/keys"):
			_ = json.NewEncoder(w).Encode(f.keys)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/keys"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			title, _ := body["title"].(string)
			key, _ := body["key"].(string)
			for _, k := range f.keys {
				if k.Key == key {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusUnprocessableEntity)
					fmt.Fprint(w, `{"message":"Validation Failed"}`)
					return
				}
			}
			f.posts.Add(1)
			f.keys = append(f.keys, deployKey{ID: int64(len(f.keys)) + 1, Title: title, Key: key})
			if f.dropFirst && f.posts.Load() == 1 {
				if hj, ok := w.(http.Hijacker); ok {
					conn, _, _ := hj.Hijack()
					_ = conn.Close()
				}
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": f.keys[len(f.keys)-1].ID})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func testClient(t *testing.T, h http.Handler) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	old := apiBase
	apiBase = srv.URL
	t.Cleanup(func() { apiBase = old })
	// One attempt: the test drives retries itself, as a caller re-running the launch step would.
	return &Client{token: "tok", http: srv.Client(), retryPolicy: &retry.Policy{Attempts: 1}}
}

// TestAddDeployKeyIdempotent checks safe retries: creating twice with the same keypair (the
// session's logical operation) yields one GitHub key and one id, even when the first POST
// created the key server-side but its response was lost.
func TestAddDeployKeyIdempotent(t *testing.T) {
	for _, drop := range []bool{false, true} {
		f := &fakeKeys{dropFirst: drop}
		c := testClient(t, f.handler())
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		const title, pub = "sortie 1207-120000", "ssh-ed25519 AAAAtest"
		id1, err1 := c.AddDeployKey(ctx, "o/r", title, pub)
		id2, err2 := c.AddDeployKey(ctx, "o/r", title, pub)
		// The lost-response case must reconcile inside the first call
		// (AddDeployKey re-lists and adopts the key its POST created) and
		// return the id with no error: a failure for a key that exists
		// would leave rm/rollback no id to delete.
		if err1 != nil || id1 == 0 {
			t.Fatalf("drop=%v: first call = id %d, %v; want the created key reconciled, no error", drop, id1, err1)
		}
		if err2 != nil {
			t.Fatalf("drop=%v: second call: %v", drop, err2)
		}
		if id1 != id2 {
			t.Errorf("drop=%v: ids differ across runs: %d vs %d", drop, id1, id2)
		}
		if len(f.keys) != 1 || f.keys[0].ID != id2 {
			t.Errorf("drop=%v: keys = %+v, want exactly one key with id %d (posts=%d)", drop, f.keys, id2, f.posts.Load())
		}
		if got := f.posts.Load(); got != 1 {
			t.Errorf("drop=%v: POSTs = %d, want 1 (second run must adopt, not re-create)", drop, got)
		}
		// A different keypair must create a second key.
		id3, err := c.AddDeployKey(ctx, "o/r", title, "ssh-ed25519 AAAAother")
		if err != nil || id3 == id2 || len(f.keys) != 2 {
			t.Errorf("different keypair: id=%d err=%v keys=%d; want a new key", id3, err, len(f.keys))
		}
	}
}
