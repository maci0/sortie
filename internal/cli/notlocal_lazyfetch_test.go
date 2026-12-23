package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// In a partial clone git fetches a missing object, running the upload-pack command the repository
// names. rm only asks whether the object is here.
func TestLocalObjectsDoesNotFetch(t *testing.T) {
	if err := exec.Command("git", "--no-lazy-fetch", "version").Run(); err != nil {
		t.Skip("this git cannot turn lazy fetches off")
	}
	dir, marker := t.TempDir(), filepath.ToSlash(filepath.Join(t.TempDir(), "ran"))
	git(t, dir, "init", "-q")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "base")
	git(t, dir, "remote", "add", "origin", dir)
	for k, v := range map[string]string{
		"core.repositoryFormatVersion": "1", "extensions.partialClone": "origin",
		"remote.origin.promisor": "true", "remote.origin.uploadpack": "touch '" + marker + "'; git-upload-pack",
	} {
		git(t, dir, "config", k, v)
	}
	head := git(t, dir, "rev-parse", "HEAD")
	have := localObjectsCtx(t.Context(), dir, []string{head, strings.Repeat("b", 40)})
	if len(have) != 1 || !have[head] {
		t.Errorf("localObjectsCtx = %v, want only %s", have, head)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the check ran the repository's upload-pack command")
	}
}
