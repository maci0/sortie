package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// AGENTS.md is loaded whole into every agent session; pinning its links and
// load-bearing paths makes a rename fail make check instead of silently
// misleading agents.
func TestAgentsFileReferences(t *testing.T) {
	root := filepath.Join("..", "..")
	b, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
	if err != nil {
		t.Fatalf("AGENTS.md not readable from test dir: %v", err)
	}
	text := string(b)

	// Every relative markdown link and backticked path in AGENTS.md must exist.
	linkRe := regexp.MustCompile(`\]\(([^)]+)\)`)
	for _, m := range linkRe.FindAllStringSubmatch(text, -1) {
		p, _, _ := strings.Cut(m[1], "#")
		if _, err := os.Stat(filepath.Join(root, p)); err != nil {
			t.Errorf("AGENTS.md link %q: %v", m[1], err)
		}
	}
	pathRe := regexp.MustCompile("`((?:internal|docs)/[A-Za-z0-9_./-]+)`")
	for _, m := range pathRe.FindAllStringSubmatch(text, -1) {
		p := m[1]
		if strings.HasSuffix(p, "/") || strings.Contains(p, "*") {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, p)); err != nil {
			t.Errorf("AGENTS.md path %q: %v", p, err)
		}
	}
	// CLAUDE.md must stay a symlink to AGENTS.md (single source).
	if fi, err := os.Lstat(filepath.Join(root, "CLAUDE.md")); err != nil {
		t.Errorf("CLAUDE.md: %v", err)
	} else if fi.Mode()&os.ModeSymlink == 0 {
		t.Error("CLAUDE.md is not a symlink to AGENTS.md")
	} else if tgt, _ := os.Readlink(filepath.Join(root, "CLAUDE.md")); tgt != "AGENTS.md" {
		t.Errorf("CLAUDE.md -> %q, want AGENTS.md", tgt)
	}
	// Release asset names AGENTS.md promises must match update's builder.
	for _, asset := range []string{"sortie_X.Y.Z_<os>_<arch>", "checksums.txt", "LICENSE", "THIRD-PARTY-LICENSES.txt", "sortie_X.Y.Z.cdx.json"} {
		if !strings.Contains(text, asset) {
			t.Errorf("AGENTS.md lost the release asset name %q", asset)
		}
	}
	// Per-command help anchors AGENTS.md names stay where it says.
	for _, anchor := range []string{"fs.Usage", "internal/cli/cmds.go", "internal/cli/update.go"} {
		if !strings.Contains(text, anchor) {
			t.Errorf("AGENTS.md lost the per-command help anchor %q", anchor)
		}
	}
	// Gate and secret anchors AGENTS.md names: both test-collection scripts,
	// changelog and makefile pins, gofmt scope, `make cross`, and public-half
	// derivation (never the sibling `.pub`) for cloud and provider backends.
	for _, anchor := range []string{"scripts/check_test_collection.py", "check_test_collection_test.py", "scripts/check_changelog.py", "scripts/makefile_pins_test.py", "gofmt -s -l cmd internal", "make cross", "vm.FileKeyPubAndErr", "vm.UsablePubKey", "profileEnvs"} {
		if !strings.Contains(text, anchor) {
			t.Errorf("AGENTS.md lost the gate/secret anchor %q", anchor)
		}
	}
}
