package backend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Decoding only the first JSON value dropped whatever followed it when the file was written back.
func TestTrustAgyWorkspaceRefusesTrailingData(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const body = `{"a":1} {"b":2}`
	path := writeHomeFile(t, ".gemini/antigravity-cli/settings.json", body)
	err := trustAgyWorkspace(t.Context(), "/new")
	if got, _ := os.ReadFile(path); err == nil || string(got) != body {
		t.Errorf("trust = %v, file now %s", err, got)
	}
}

// A settings file kept in a dotfiles directory stays a link: replacing it left the original behind
// without the later changes.
func TestTrustAgyWorkspaceKeepsSymlink(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	target := writeHomeFile(t, "dotfiles/agy.json", `{"a":1}`)
	link := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skip(err) // Windows without the privilege
	}
	// The temp sweep must not take files of others in that directory.
	backup := writeHomeFile(t, "dotfiles/.settings-backup", "keep")
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(backup, old, old); err != nil {
		t.Fatal(err)
	}
	if err := trustAgyWorkspace(t.Context(), "/new"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(backup); err != nil {
		t.Error(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link was replaced: %v, %v", fi.Mode(), err)
	}
	if got, _ := os.ReadFile(target); !strings.Contains(string(got), "/new") || !strings.Contains(string(got), `"a"`) {
		t.Errorf("target = %s", got)
	}
}
