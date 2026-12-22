package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A session file with trailing data after the JSON object (a second object,
// or garbage) is corrupt per Load's contract, but Decode alone accepts the
// first value and silently ignores the rest.
func TestLoadRejectsTrailingData(t *testing.T) {
	st := Store{Dir: t.TempDir()}
	for name, tc := range map[string]struct{ id, body string }{
		"trailing object":  {"0101-000000", `{"id":"0101-000000","backend":"grok"} {"id":"x"}`},
		"trailing garbage": {"0102-000000", "{\"id\":\"0102-000000\",\"backend\":\"grok\"}\nnot json\n"},
	} {
		id, body := tc.id, tc.body
		if err := os.WriteFile(filepath.Join(st.Dir, id+".json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Load(id); err == nil || !strings.Contains(err.Error(), "corrupt") {
			t.Errorf("%s: Load err = %v, want corrupt refusal", name, err)
		}
	}
}
