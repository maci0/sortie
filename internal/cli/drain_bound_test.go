package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// More not-on-remote commits than maxDrainCheckLines fails the rm work
// check closed: plain rm refuses and wipes nothing; --force records the
// "unchecked:" evidence line (no sha list, so no truncated evidence) and
// wipes. One `git fast-import` process creates the commits, not 4096 forks.
func TestRemoveOversizedWorkCheckFailsClosed(t *testing.T) {
	f := newFixture(t)
	repo := filepath.Join(f.remoteD, "repo")
	head := git(t, repo, "rev-parse", "HEAD")
	var sb strings.Builder
	sb.WriteString("blob\nmark :1\ndata 1\nx\n")
	prev := ""
	for i := range maxDrainCheckLines {
		m := 100000 + i
		sb.WriteString("commit refs/heads/main\n")
		sb.WriteString("mark :" + strconv.Itoa(m) + "\n")
		sb.WriteString("committer t <t@example.com> 0 +0000\n")
		sb.WriteString("data 6\nextra\n")
		if prev == "" {
			sb.WriteString("from " + head + "\n")
		} else {
			sb.WriteString("from :" + prev + "\n")
		}
		sb.WriteString("M 100644 :1 x\n")
		prev = strconv.Itoa(m)
	}
	cmd := exec.Command("git", "-c", "user.name=t", "-c", "user.email=t@example.com", "-C", repo, "fast-import", "--quiet")
	cmd.Stdin = strings.NewReader(sb.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fast-import: %v\n%s", err, out)
	}
	git(t, repo, "reset", "-q", "--hard", "HEAD")
	// Plus the fixture's machine-only commit: maxDrainCheckLines+1 lines.
	if err := f.run("rm", f.s.ID); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("plain rm oversized check = %v, want refuse over cap\n%s%s", err, f.out, f.err)
	}
	if _, err := os.Stat(f.remoteD); err != nil {
		t.Errorf("plain rm over cap wiped the session dir: %v", err)
	}
	if !f.app.Store.Exists(f.s.ID) {
		t.Error("plain rm over cap forgot the session")
	}
	if err := f.run("rm", "--force", f.s.ID); err != nil {
		t.Fatalf("rm --force oversized check: %v\n%s%s", err, f.out, f.err)
	}
	if b := f.droppedEvidence(t); !strings.HasPrefix(b, "unchecked:") || !strings.Contains(b, "more than") {
		t.Errorf("dropped evidence = %q, want unchecked over-cap line", b)
	}
	if _, err := os.Stat(f.remoteD); err == nil {
		t.Error("rm --force left the session directory on the server")
	}
}
