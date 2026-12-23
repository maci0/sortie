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
	check := func(t *testing.T) {
		have := localObjectsCtx(t.Context(), dir, []string{head, strings.Repeat("b", 40)})
		if len(have) != 1 || !have[head] {
			t.Errorf("localObjectsCtx = %v, want only %s", have, head)
		}
		if _, err := os.Stat(marker); err == nil {
			t.Error("the check ran the repository's upload-pack command")
		}
	}
	t.Run("this git", check)
	t.Run("git before 2.39.4", func(t *testing.T) { // ignores GIT_NO_LAZY_FETCH
		real, err := exec.LookPath("git")
		if err != nil {
			t.Fatal(err)
		}
		bin := t.TempDir()
		if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nunset GIT_NO_LAZY_FETCH\nexec '"+real+"' \"$@\"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		check(t)
	})
}
