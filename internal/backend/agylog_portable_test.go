package backend

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// agyLog, like cli.cacheDir, honors a padded-absolute XDG_CACHE_HOME and
// treats a blank one as unset (home cache); os.UserCacheDir errors on both,
// and a TempDir fallback would split the agy log from the cache.
func TestAgyLogCacheDirRules(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	s := &session.Session{ID: "1207-150000"}

	abs := filepath.Join(t.TempDir(), "cache")
	t.Setenv("XDG_CACHE_HOME", "  "+abs+"  ")
	gotAbs, err := agyLog(s)
	if err != nil {
		t.Fatalf("padded-absolute XDG: agyLog err = %v", err)
	}
	if want := filepath.Join(abs, "sortie", "agy", s.ID+".log"); gotAbs != want {
		t.Errorf("padded-absolute XDG: agyLog = %q, want %q", gotAbs, want)
	}

	t.Setenv("XDG_CACHE_HOME", "   ")
	got, err := agyLog(s)
	if err != nil {
		t.Fatalf("blank XDG: agyLog err = %v", err)
	}
	if !filepath.IsAbs(got) {
		t.Fatalf("blank XDG: agyLog = %q, want absolute path", got)
	}
	// Blank is unset: platform cache dir (cli.cacheDir rule), never a
	// relative "   " path or a hardcoded ~/.cache split from other cache files.
	if runtime.GOOS == "linux" {
		want := filepath.Join(home, ".cache", "sortie", "agy", s.ID+".log")
		if got != want {
			t.Errorf("blank XDG: agyLog = %q, want %q", got, want)
		}
	} else if want, err := userCacheDir(); err != nil {
		t.Fatalf("userCacheDir() = %v", err)
	} else if want2 := filepath.Join(want, "sortie", "agy", s.ID+".log"); got != want2 {
		t.Errorf("blank XDG: agyLog = %q, want %q (platform cache dir)", got, want2)
	}

	// Relative XDG_CACHE_HOME errors (like cli.cacheDir), never falls back
	// to the temp dir.
	t.Setenv("XDG_CACHE_HOME", "relative/cache")
	if got, err := agyLog(s); err == nil || !strings.Contains(err.Error(), "relative") {
		t.Errorf("relative XDG: agyLog = %q, %v, want relative refusal", got, err)
	}
	if v, ok := os.LookupEnv("XDG_CACHE_HOME"); !ok || v == "" {
		t.Fatal("test setup lost XDG_CACHE_HOME")
	}
}

// agyLogPath is agyLog for tests that plant or read the log: a resolution
// error is a test-environment failure, not behavior.
func agyLogPath(s *session.Session) string {
	p, err := agyLog(s)
	if err != nil {
		panic(err)
	}
	return p
}
