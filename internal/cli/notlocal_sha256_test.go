package cli

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

// A SHA-256 repo names commits by 64 hex digits, so rm's work check must query
// those like 40-hex ones. A 40-only filter leaves them unqueried, and every
// commit pull already fetched is reported as machine-only work, refusing a
// plain rm.
func TestNotLocalDropsSHA256ObjectIDs(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "--object-format=sha256"},
		{"-c", "user.name=sortie", "-c", "user.email=sortie@example.com", "commit", "-q", "--allow-empty", "-m", "work"},
	} {
		c := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Skipf("git %v: %v %s", args, err, out)
		}
	}
	sha := strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
	if len(sha) != 64 {
		t.Fatalf("rev-parse HEAD = %q (%d digits), want a 64-digit id", sha, len(sha))
	}
	if got := notLocalCtx(context.Background(), dir, sha+" work"); got != "" {
		t.Errorf("notLocalCtx kept a commit the local repo has: %q", got)
	}
	if got := notLocalCtx(context.Background(), dir, strings.Repeat("b", 64)+" elsewhere"); got == "" {
		t.Error("notLocalCtx dropped a commit the local repo lacks")
	}
}

// The marker is a tree id too, and a SHA-256 repo's is 64 digits long.
func TestWorkCheckLinesSHA256Marker(t *testing.T) {
	if got := workCheckLines(strings.Repeat("a", 64) + " uncommitted changes"); got != 0 {
		t.Errorf("workCheckLines(64-digit marker) = %d, want 0", got)
	}
}

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := c.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return string(out)
}
