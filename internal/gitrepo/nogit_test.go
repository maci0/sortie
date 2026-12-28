package gitrepo

import "testing"

func TestMissingGit(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := CheckCtx(t.Context()); err == nil || err.Error() != "git is not on PATH" {
		t.Errorf("CheckCtx without git = %v", err)
	}
}
