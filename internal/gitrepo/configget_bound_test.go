package gitrepo

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestConfigReadBoundByWaitDelay pins configRead to execctx: a fake git that
// exits at once but leaves a child holding its stdout pipe must not block
// until that child exits (30s here). execctx's WaitDelay bounds the wait
// (~5s); a plain CommandContext would wait the full 30s, holding the
// goroutine and pipe fd.
func TestConfigReadBoundByWaitDelay(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fake git")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\nsleep 30 &\necho hi\nexit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	start := time.Now()
	_, _ = configRead(dir, "remote", "get-url", "origin")
	if elapsed := time.Since(start); elapsed >= 20*time.Second {
		t.Fatalf("configRead waited %s for a pipe-holding grandchild; want the WaitDelay bound", elapsed)
	}
}

// A config value past the cap must fail, not buffer whole: configRead reads
// a repo-controlled .git/config (its origin URL), so an unbounded Output()
// lets a planted config allocate without limit on the restore path. A stub
// git on PATH spews past the cap.
func TestConfigReadCapsOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("stub git is a shell script")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\nhead -c 200000 /dev/zero | tr '\\0' 'a'\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := configRead(dir, "remote", "get-url", "origin")
	if err == nil {
		t.Fatalf("configRead over cap = %d bytes, nil error; want a cap failure", len(out))
	}
	if len(out) > 64<<10 {
		t.Fatalf("configRead returned %d bytes past the cap", len(out))
	}
	if !strings.Contains(err.Error(), "get-url") && !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("error %q does not name the config read or the cap", err)
	}
}
