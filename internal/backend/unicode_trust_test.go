package backend

import (
	"os"
	"strings"
	"testing"
)

func TestTrustAgyPreservesUnrelatedNumbers(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path := writeHomeFile(t, ".gemini/antigravity-cli/settings.json",
		`{"trustedWorkspaces":[],"n":9007199254740993,"f":1.50,"keep":"x"}`)
	if err := trustAgyWorkspace(t.Context(), "/new"); err != nil {
		t.Fatal(err)
	}
	out, _ := os.ReadFile(path)
	if !strings.Contains(string(out), "9007199254740993") {
		t.Errorf("agy settings corrupted unrelated large int: %s", out)
	}
	if !strings.Contains(string(out), `"keep": "x"`) && !strings.Contains(string(out), `"keep":"x"`) {
		t.Errorf("agy settings lost unrelated field: %s", out)
	}
}
