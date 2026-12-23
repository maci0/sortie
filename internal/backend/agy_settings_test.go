package backend

import (
	"os"
	"testing"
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
