package backend

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/maci0/sortie/internal/textbound"
)

func TestParseHostUnicodeAndIDNA(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"B\u00dcCHER.example":         "xn--bcher-kva.example:22",
		"b\u00fccher.example":         "xn--bcher-kva.example:22",
		"Bu\u0308cher.example":        "xn--bcher-kva.example:22", // NFD ü
		"EXAMPLE.com":                 "example.com:22",
		"me@B\u00dcCHER.example:2222": "xn--bcher-kva.example:2222",
	}
	for spec, wantSuffix := range cases {
		_, addr, err := parseHost(spec)
		if err != nil {
			t.Errorf("parseHost(%q) err=%v", spec, err)
			continue
		}
		if !strings.HasSuffix(addr, wantSuffix) || !utf8.ValidString(addr) {
			t.Errorf("parseHost(%q) = %q, want suffix %q valid UTF-8", spec, addr, wantSuffix)
		}
		if strings.Contains(addr, "\u0130") {
			t.Errorf("parseHost(%q) mangled Turkish I: %q", spec, addr)
		}
	}
	// Invalid UTF-8 host must be rejected, not dialled with replacement chars.
	if _, _, err := parseHost(string([]byte{'b', 0xff, 'x'})); err == nil {
		t.Error("parseHost accepted invalid UTF-8 host")
	}
	// Turkish İ host: IDNA maps it (not ToLower expansion); no combining dot above in the A-label.
	if _, addr, err := parseHost("\u0130stanbul.example"); err == nil {
		if strings.Contains(addr, "i\u0307") {
			t.Errorf("Turkish İ expanded by ToLower: %q", addr)
		}
		if !utf8.ValidString(addr) {
			t.Errorf("Turkish İ addr invalid UTF-8: %q", addr)
		}
	}
}

func TestTrustDedupNFCNFD(t *testing.T) {
	nfc := "/r/caf\u00e9"
	nfd := "/r/cafe\u0301"
	// agy: NFD existing entry must match NFC query.
	t.Setenv("HOME", t.TempDir())
	path := writeHomeFile(t, ".gemini/antigravity-cli/settings.json", "{\"trustedWorkspaces\":[\"/r/cafe\\u0301\"],\"other\":\"keep\"}")
	if err := trustAgyWorkspace(t.Context(), nfc); err != nil {
		t.Fatal(err)
	}
	out, _ := os.ReadFile(path)
	// Stored list: exactly one entry, the pre-existing NFD path verbatim
	// (dedup must not append an NFC spelling beside it).
	var settings struct {
		Trusted []string `json:"trustedWorkspaces"`
		Other   string   `json:"other"`
	}
	if err := json.Unmarshal(out, &settings); err != nil {
		t.Fatalf("agy settings after NFC trust: %v\n%s", err, out)
	}
	if len(settings.Trusted) != 1 || settings.Trusted[0] != nfd || settings.Other != "keep" {
		t.Errorf("agy trustedWorkspaces = %q (other=%q), want exactly the existing NFD entry", settings.Trusted, settings.Other)
	}
	// Re-trust leaves the file unchanged.
	before := string(out)
	if err := trustAgyWorkspace(t.Context(), nfd); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if string(after) != before {
		t.Errorf("agy re-trust with NFD variant changed settings: before=%q after=%q", before, after)
	}
}

// A user or host that parseHost accepts must also load from a session file, which refuses every rune
// HasControl or HasVariationSelector reports. Otherwise the launch fails after the machine started.
func TestHostControlCoversSessionValidation(t *testing.T) {
	t.Parallel()
	for r := rune(1); r <= utf8.MaxRune; r++ {
		if s := string(r); utf8.ValidRune(r) && !hasHostControl(r) && (textbound.HasControl(s) || textbound.HasVariationSelector(s)) {
			t.Errorf("%U passes parseHost and fails session validation", r)
		}
	}
}
