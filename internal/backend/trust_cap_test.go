package backend

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// trustedWorkspaces grows one entry per session dir and Release never
// removes entries, so past maxTrustedWorkspaces a new trust fails rather
// than grow the settings file without bound.
func TestTrustAgyWorkspaceCap(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	list := make([]any, maxTrustedWorkspaces)
	for i := range list {
		list[i] = fmt.Sprintf("/stale-%d", i)
	}
	b, _ := json.Marshal(map[string]any{"trustedWorkspaces": list})
	path := writeHomeFile(t, ".gemini/antigravity-cli/settings.json", string(b))
	if err := trustAgyWorkspace(t.Context(), "/new"); err == nil {
		t.Error("trustAgyWorkspace past cap succeeded")
	}
	// An already-trusted dir still short-circuits at cap (no growth).
	if err := trustAgyWorkspace(t.Context(), "/stale-0"); err != nil {
		t.Errorf("trustAgyWorkspace for existing entry at cap: %v", err)
	}
	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "/new") {
		t.Error("settings grew past cap with a new entry")
	}
}
