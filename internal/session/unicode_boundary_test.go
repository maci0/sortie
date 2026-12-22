package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// hasControl must also catch what validate alone misses on fields that
// reach remote shell commands / logs: U+061C (arabic letter mark), U+180E,
// U+206A-206F include annotation controls beyond the word joiner, U+2028/
// U+2029 line separators, invisible Mn/Lo fillers IDNA/display drop
// (U+034F, U+115F/U+1160, U+17B4/U+17B5), and lone surrogate escapes
// (which encoding/json decodes to U+FFFD, silently corrupting the stored
// field). Variation selectors appear in legitimate emoji/branch names, so
// they pass. A U+FFFD decoded from a surrogate is distinguishable only
// pre-decode, so the raw file bytes are scanned for \ud800-\udfff escapes.
func TestValidateRejectsFormatChars(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	for _, tc := range []struct{ name, body, id string }{
		{"alm", "{\"id\":\"0101-000000\",\"backend\":\"ssh\",\"branch\":\"main\u061Cevil\"}", "0101-000000"},
		{"mongol", "{\"id\":\"0102-000000\",\"backend\":\"ssh\",\"branch\":\"main\u180Eevil\"}", "0102-000000"},
		{"annot", "{\"id\":\"0103-000000\",\"backend\":\"ssh\",\"branch\":\"main\uFFF9evil\"}", "0103-000000"},
		{"surr", "{\"id\":\"0106-000000\",\"backend\":\"ssh\",\"branch\":\"main\\ud800evil\"}", "0106-000000"},
		{"ls", "{\"id\":\"0111-000000\",\"backend\":\"ssh\",\"branch\":\"main\u2028evil\"}", "0111-000000"},
		{"ps", "{\"id\":\"0112-000000\",\"backend\":\"ssh\",\"branch\":\"main\u2029evil\"}", "0112-000000"},
		{"cgj", "{\"id\":\"0113-000000\",\"backend\":\"ssh\",\"branch\":\"main\u034fevil\"}", "0113-000000"},
		{"fill", "{\"id\":\"0114-000000\",\"backend\":\"ssh\",\"branch\":\"main\u115fevil\"}", "0114-000000"},
	} {
		if err := os.WriteFile(filepath.Join(st.Dir, tc.id+".json"), []byte(tc.body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Load(tc.id); err == nil {
			t.Errorf("%s: Load accepted %q", tc.name, tc.body)
		}
	}
	// Surrogate pair escape decodes to a valid astral rune: must still load
	// (json combines the pair), proving the scan rejects lone halves only.
	pair := "{\"id\":\"0107-000000\",\"backend\":\"ssh\",\"branch\":\"main\\ud83d\\ude00\"}"
	id := "0107-000000"
	if err := os.WriteFile(filepath.Join(st.Dir, id+".json"), []byte(pair), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := st.Load(id)
	if err != nil {
		t.Errorf("paired surrogate escape rejected: %v", err)
	} else if !strings.Contains(s.Branch, "😀") {
		t.Errorf("paired surrogate decoded to %q, want emoji", s.Branch)
	}
	// Legitimate Unicode branch names (combining marks, astral, VS) still load.
	ok := &Session{ID: NewID(time.Now()), Backend: "ssh", Branch: "café-😀-✈️"}
	if err := st.Save(ok); err != nil {
		t.Fatalf("Save legit Unicode branch: %v", err)
	}
}

// A crafted SSH addr parseHost never emits (uppercase host, raw Unicode
// host, empty labels) must not load or save: SplitHostPort accepts
// "EXAMPLE.com:22" and "bücher.example:22", but dialing and known_hosts
// lookups are byte-exact against the stored lowercase A-label form.
func TestValidateSSHAddrCanonical(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	for _, addr := range []string{
		"EXAMPLE.com:22",
		"bücher.example:22",
		"𐀀.example:22",
		"host..example:22",
		".example.com:22",
		"example.com:22 ",
		"example.com:022",
		"[2001:DB8::1]:22",
	} {
		s := &Session{ID: NewID(time.Now()), Backend: "ssh", Transport: TransportSSH, Addr: addr}
		if err := s.validate(); err == nil {
			t.Errorf("validate accepted non-canonical ssh addr %q", addr)
		}
		if err := st.Save(s); err == nil {
			t.Errorf("Save accepted non-canonical ssh addr %q", addr)
		}
	}
	for _, addr := range []string{"example.com:22", "xn--bcher-kva.example:22", "[2001:db8::1]:22", "127.0.0.1:2222"} {
		s := &Session{ID: NewID(time.Now()), Backend: "ssh", Transport: TransportSSH, Addr: addr}
		if err := s.validate(); err != nil {
			t.Errorf("validate rejected canonical ssh addr %q: %v", addr, err)
		}
	}
}
