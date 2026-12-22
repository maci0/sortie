//go:build unix

package github

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// The gh branch of TokenCtx must trim like the env branch
// (textbound.TrimEnvToken): a BOM-prefixed token (a gh build writing a
// UTF-8 BOM, e.g. on Windows) survives strings.TrimSpace into the
// Authorization header and fails as a cryptic 401, while the same token
// via GH_TOKEN works.
func TestTokenGhOutputTrimmed(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\nprintf '\\357\\273\\277gh-token\\n'\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	got, err := TokenCtx(context.Background())
	if err != nil || got != "gh-token" {
		t.Errorf("TokenCtx with BOM gh output = %q, %v; want gh-token", got, err)
	}
}
