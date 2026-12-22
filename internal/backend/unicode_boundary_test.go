package backend

import (
	"os"
	"strings"
	"testing"
	"unicode/utf8"
)

// Agy trust stores the canonical (NFC, cleaned) form it dedups on: a raw
// NFD/trailing-slash entry cleans differently on a later NFC lookup, and
// the agy CLI may not match it byte-for-byte against the path it opens.
func TestTrustAgyStoresCanonicalForm(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path := writeHomeFile(t, ".gemini/antigravity-cli/settings.json", "{\"trustedWorkspaces\":[]}")
	if err := trustAgyWorkspace(t.Context(), "/r/café/"); err != nil {
		t.Fatal(err)
	}
	out, _ := os.ReadFile(path)
	if !utf8.Valid(out) {
		t.Fatalf("settings invalid UTF-8: %q", out)
	}
	// Canonical entry is the NFC cleaned path; re-trust in either form is a no-op.
	before := string(out)
	if err := trustAgyWorkspace(t.Context(), "/r/café"); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if string(after) != before {
		t.Errorf("re-trust changed settings: before=%s after=%s", before, after)
	}
	if !strings.Contains(string(after), "/r/caf") {
		t.Errorf("canonical path missing: %s", after)
	}
	// Stored entry is cleaned (no trailing slash) and NFC: no raw NFD
	// cafe<combining acute>.
	if strings.Contains(string(after), "café/") {
		t.Errorf("stored raw NFD+slash entry: %s", after)
	}
}

// Rewriting agy's settings must not lossily re-encode values it does not
// own: invalid UTF-8 anywhere is refused (json would substitute U+FFFD),
// and numbers keep their spelling (float64 turns 9007199254740993 into
// ...992 and 1.50 into 1.5).
func TestTrustAgyPreservesUnrelatedSettings(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	bad := append([]byte(`{"trustedWorkspaces":[],"x":"`), 0xff)
	bad = append(bad, '"', '}')
	badPath := writeHomeFile(t, ".gemini/antigravity-cli/settings.json", string(bad))
	if err := trustAgyWorkspace(t.Context(), "/tmp/repo"); err == nil {
		t.Error("trustAgyWorkspace accepted settings with invalid UTF-8")
	}
	if out, _ := os.ReadFile(badPath); string(out) != string(bad) {
		t.Errorf("refused trust rewrote settings: %q", out)
	}
	t.Setenv("HOME", t.TempDir())
	path := writeHomeFile(t, ".gemini/antigravity-cli/settings.json", `{"trustedWorkspaces":[],"n":9007199254740993,"f":1.50}`)
	if err := trustAgyWorkspace(t.Context(), "/tmp/repo"); err != nil {
		t.Fatal(err)
	}
	out, _ := os.ReadFile(path)
	if !strings.Contains(string(out), "9007199254740993") || !strings.Contains(string(out), "1.50") {
		t.Errorf("trust corrupted unrelated numbers: %s", out)
	}
}

// Invalid UTF-8 must not be silently replaced in the workspace settings.
func TestTrustRejectsInvalidUTF8Dir(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	bad := string([]byte{0xff}) + "/repo"
	agyPath := writeHomeFile(t, ".gemini/antigravity-cli/settings.json", "{\"trustedWorkspaces\":[],\"other\":\"keep\"}")
	if err := trustAgyWorkspace(t.Context(), bad); err == nil {
		t.Error("trustAgyWorkspace accepted invalid-UTF8 dir")
	}
	out, _ := os.ReadFile(agyPath)
	if strings.Contains(string(out), "\ufffd") {
		t.Errorf("agy settings corrupted with U+FFFD: %q", out)
	}
}
