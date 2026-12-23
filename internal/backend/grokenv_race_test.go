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

// Launches beside another one read the environment and usually change nothing. Queued on the lock,
// 32 parallel replicas at 1.5 s a read exceed lockTimeout, and the last ones fail.
func TestOverlappingLaunchReadsWithoutLock(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	const repo = "github.com/o/r"
	old := lockTimeout
	lockTimeout = 20 * time.Millisecond
	t.Cleanup(func() { lockTimeout = old })
	lock, err := acquireGrokEnvLock(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.release()

	fakeGrokEnvServer(t, `{"install":"make deps"}`)
	if _, err := prepareGrokEnv(t.Context(), repo, false, time.Now(), nil); err != nil {
		t.Errorf("nothing to change: %v", err)
	}
	// A write still needs the lock.
	fakeGrokEnvServer(t, `{"terminals":[{"name":"sortie-tailcat","command":"old"}]}`)
	if _, err := prepareGrokEnv(t.Context(), repo, false, time.Now(), nil); err == nil {
		t.Error("changed the environment beside another launch's write")
	}
}

// Replicas with the boot rendezvous find their terminal already there and must not queue either. The
// last ones would lose their boot start.
func TestBootLaunchReadsWithoutLock(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	const repo = "github.com/o/r"
	fakeGrokEnvServer(t, `{"install":"make deps"}`)
	command := func(seed string, date time.Time) (string, error) {
		return bootTestRendezvous().bootCommand(seed, date, bootTestKey)
	}
	seed, err := prepareGrokEnv(t.Context(), repo, false, bootTestDate, command)
	if err != nil {
		t.Fatal(err)
	}
	old := lockTimeout
	lockTimeout = 20 * time.Millisecond
	t.Cleanup(func() { lockTimeout = old })
	lock, err := acquireGrokEnvLock(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.release()
	if got, err := prepareGrokEnv(t.Context(), repo, false, bootTestDate, command); err != nil || got != seed {
		t.Errorf("a current terminal: seed %q, want %q, %v", got, seed, err)
	}
	// A renewal and an install refresh write, so they need the lock.
	if _, err := prepareGrokEnv(t.Context(), repo, false, bootTestDate.Add(bootRenew), command); err == nil {
		t.Error("renewed the terminal beside another launch's write")
	}
	if _, err := prepareGrokEnv(t.Context(), repo, true, bootTestDate, command); err == nil {
		t.Error("refreshed the install beside another launch's write")
	}
}
