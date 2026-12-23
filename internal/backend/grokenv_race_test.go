//go:build unix

package backend

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeGrokEnvServer is a stateful stand-in for the personal-environment
// RPCs: every Set replaces the stored document, Get reads it back.
func fakeGrokEnvServer(t *testing.T, initial string) {
	t.Helper()
	var mu sync.Mutex
	stored := initial
	seen := map[string]bool{initial: true}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/SetPersonalEnvironmentJson"):
			if !seen[body["environmentJson"]] {
				stored = body["environmentJson"]
				seen[stored] = true
			}
			_, _ = w.Write([]byte(`{}`))
		case strings.HasSuffix(r.URL.Path, "/GetPersonalEnvironmentJson"):
			_ = json.NewEncoder(w).Encode(map[string]string{"environmentJson": stored})
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	stubRPC(t, srv)
}

func TestConcurrentGrokPreparation(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	fakeGrokEnvServer(t, `{"install":"make deps","start":"true # sortie","terminals":[{"name":"sortie-tailcat","command":"old"}]}`)
	const repo = "github.com/o/r"
	var wg sync.WaitGroup
	for _, sole := range []bool{true, false} {
		wg.Go(func() {
			if _, err := prepareGrokEnv(context.Background(), repo, sole, time.Now(), nil); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	got, err := grokEnvJSON(context.Background(), repo)
	if err != nil || !sameJSON(got, `{"install":"make deps","terminals":[]}`) {
		t.Fatal("unexpected environment", err)
	}
}
