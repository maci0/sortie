package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/retry"
)

// sweepFake serves a deploy-key list and deletes by id.
type sweepFake struct{ keys []deployKey }

func (f *sweepFake) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/keys"):
			_ = json.NewEncoder(w).Encode(f.keys)
		case r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/keys/"):
			id, _ := strconv.ParseInt(r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:], 10, 64)
			for i, k := range f.keys {
				if k.ID == id {
					f.keys = append(f.keys[:i], f.keys[i+1:]...)
					w.WriteHeader(http.StatusNoContent)
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

// The sweep deletes every key with the session title (including duplicates
// a lost-response retry may have created) and nothing else; a rerun
// deletes nothing and succeeds.
func TestDeleteDeployKeysByTitleSweep(t *testing.T) {
	f := &sweepFake{keys: []deployKey{
		{ID: 1, Title: "sortie 1207-120000", Key: "ssh-ed25519 AAAA1"},
		{ID: 2, Title: "sortie 1207-120000", Key: "ssh-ed25519 AAAA2"},
		{ID: 3, Title: "sortie 1207-120001", Key: "ssh-ed25519 AAAA3"},
		{ID: 4, Title: "someone else", Key: "ssh-ed25519 AAAA4"},
	}}
	srv := httptest.NewServer(f.handler())
	defer srv.Close()
	old := apiBase
	apiBase = srv.URL
	defer func() { apiBase = old }()
	c := &Client{token: "tok", http: srv.Client(), retryPolicy: &retry.Policy{Attempts: 1}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const title = "sortie 1207-120000"
	n, err := c.DeleteDeployKeysByTitle(ctx, "o/r", title)
	if err != nil || n != 2 {
		t.Fatalf("sweep = n=%d err=%v, want 2, nil", n, err)
	}
	if len(f.keys) != 2 || f.keys[0].ID != 3 || f.keys[1].ID != 4 {
		t.Fatalf("remaining keys = %+v, want ids 3,4 untouched", f.keys)
	}
	// Rerun converges: nothing left to delete, still success.
	n, err = c.DeleteDeployKeysByTitle(ctx, "o/r", title)
	if err != nil || n != 0 {
		t.Fatalf("rerun sweep = n=%d err=%v, want 0, nil", n, err)
	}
	fmt.Println("ok")
}
