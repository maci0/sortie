package backend

import (
	"path/filepath"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// acquireTrustLock adds ".lock" to its target, so the grok environment and Resume locks must pass
// targets without it: a doubled suffix names files *.lock.lock.
func TestGrokLockFileNames(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	env, err := acquireGrokEnvLock(t.Context(), "github.com/o/r")
	if err != nil {
		t.Fatal(err)
	}
	defer env.release()
	target, err := resumeLockTarget(&session.Session{ID: "20261210-120000"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := acquireTrustLock(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	defer res.release()
	names, err := filepath.Glob(filepath.Join(cache, "sortie", "agy", "*"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"20261210-120000.resume.lock": true}
	for _, n := range names {
		b := filepath.Base(n)
		if filepath.Ext(b) != ".lock" || filepath.Ext(b[:len(b)-len(".lock")]) == ".lock" {
			t.Errorf("lock file %s: want one .lock suffix", b)
		}
		delete(want, b)
	}
	if len(want) > 0 || len(names) != 2 {
		t.Errorf("lock files %v; want the env lock and 20261210-120000.resume.lock", names)
	}
}
