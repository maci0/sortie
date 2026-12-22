package gitrepo

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Git subsection (driver) names are case-sensitive: filter.EvilDrv.clean
// differs from filter.evildrv.clean, and a -c override for the lowercased
// name does not neutralize it. driverOverrides must emit the listing's
// exact spelling and must not fold a non-ASCII family (Turkish İ) into a
// match.
func TestDriverOverridesPreserveSubsectionCase(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "config", "filter.EvilDrv.clean", "evil-cmd")
	gitIn(t, dir, "config", "diff.MyDiff.textconv", "evil-cmd")
	overrides, _, _ := driverOverrides(context.Background(), []string{"-C", dir, "status"})
	joined := strings.Join(overrides, " ")
	if !strings.Contains(joined, "filter.EvilDrv.clean=cat") {
		t.Errorf("overrides = %v, want exact-case filter.EvilDrv.clean=cat", overrides)
	}
	if !strings.Contains(joined, "diff.MyDiff.textconv=cat") {
		t.Errorf("overrides = %v, want exact-case diff.MyDiff.textconv=cat", overrides)
	}
	if strings.Contains(joined, "filter.evildrv.clean") {
		t.Errorf("overrides lowercased the subsection: %v", overrides)
	}
	// Functional: status through GitCtx must not execute the mixed-case driver.
	// Plant the driver config after the commit (as a crafted clone would);
	// planting before `add` would run it in the test's setup git calls.
	sentinel := filepath.Join(dir, "pwned")
	script := filepath.Join(dir, "evil.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch "+sentinel+"\ncat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "config", "user.email", "t@e.c")
	gitIn(t, dir, "config", "user.name", "t")
	if err := os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("* filter=EvilDrv\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("aaaa\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "init")
	gitIn(t, dir, "config", "filter.EvilDrv.clean", script)
	gitIn(t, dir, "config", "filter.EvilDrv.smudge", script)
	if _, err := GitCtx(context.Background(), "-C", dir, "status", "--porcelain"); err != nil {
		t.Fatalf("GitCtx status: %v", err)
	}
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("mixed-case filter driver executed despite override")
	}
	// Same-size content, old mtime: forces a hash (clean filter run).
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("bbbb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Unix(1_000_000_000, 0)
	if err := os.Chtimes(filepath.Join(dir, "f.txt"), old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := GitCtx(context.Background(), "-C", dir, "status", "--porcelain"); err != nil {
		t.Fatalf("GitCtx status (racily clean): %v", err)
	}
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("mixed-case filter driver executed on racily-clean status")
	}
}
