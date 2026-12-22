package backend

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// FuzzTrustAgyWorkspace fuzzes trustAgyWorkspace, the read-modify-rewrite
// of agy's ~/.gemini/antigravity-cli/settings.json (user/tool config):
// unrelated values survive byte-exact (RawMessage splice), a non-list
// trustedWorkspaces or invalid UTF-8 is refused (never silently dropped),
// and a dir already trusted (under Clean+NFC) is never appended twice. A
// panic on crafted settings wedges every agy launch.
func FuzzTrustAgyWorkspace(f *testing.F) {
	for _, s := range []string{
		`{}`,
		`{"trustedWorkspaces":["/existing"],"other":"keep","big":9007199254740993}`,
		`{"trustedWorkspaces":null}`,
		`{"trustedWorkspaces":"/notalist"}`,
		`{"trustedWorkspaces":[1,true,null,"/x"]}`,
		`{"trustedWorkspaces":["/r/café"]}`,
		`null`,
		`[]`,
		`{bad`,
		``,
		`{"other":1} trailing`,
		"{\"other\":\"\xff\"}",
		`{"trustedWorkspaces":["/existing",]}`,
	} {
		f.Add([]byte(s), "/new repo")
	}
	f.Add([]byte(`{"trustedWorkspaces":["/existing"]}`), "/existing/")
	f.Add([]byte(`{"trustedWorkspaces":["/r/café"]}`), "/r/café")
	f.Fuzz(func(t *testing.T, settings []byte, dir string) {
		if len(settings) > 4096 || len(dir) > 512 {
			return
		}
		home := t.TempDir()
		t.Setenv("HOME", home)
		path := writeHomeFile(t, ".gemini/antigravity-cli/settings.json", string(settings))
		before := settings
		err := trustAgyWorkspace(t.Context(), dir)
		after, rerr := os.ReadFile(path)
		if rerr != nil {
			t.Fatalf("settings vanished after trustAgyWorkspace(%q): %v", dir, rerr)
		}
		if err != nil {
			// Refusal is all-or-nothing: the file is rewritten (temp+rename)
			// only after every check passes.
			if !bytes.Equal(after, before) {
				t.Fatalf("trustAgyWorkspace(%q) refused (%v) but rewrote settings:\nbefore %q\nafter  %q", dir, err, before, after)
			}
			return
		}
		if !utf8.ValidString(dir) {
			t.Fatalf("trustAgyWorkspace accepted invalid-UTF-8 dir %q", dir)
		}
		if !utf8.Valid(after) {
			t.Fatalf("trustAgyWorkspace(%q) produced invalid UTF-8:\n%s", dir, after)
		}
		var got map[string]json.RawMessage
		dec := json.NewDecoder(bytes.NewReader(after))
		dec.UseNumber()
		if derr := dec.Decode(&got); derr != nil {
			t.Fatalf("trustAgyWorkspace(%q) produced undecodable settings (%v):\n%s", dir, derr, after)
		}
		// Unrelated keys keep their exact raw bytes (UseNumber fidelity):
		// only trustedWorkspaces may change.
		var orig map[string]json.RawMessage
		_ = json.Unmarshal(before, &orig)
		for k, v := range orig {
			if k == "trustedWorkspaces" {
				continue
			}
			compact := func(b []byte) []byte {
				var buf bytes.Buffer
				if err := json.Compact(&buf, b); err != nil {
					return b
				}
				return buf.Bytes()
			}
			if nv, ok := got[k]; !ok || !bytes.Equal(compact(nv), compact(v)) {
				t.Fatalf("trustAgyWorkspace(%q) changed unrelated key %q:\nbefore %s\nafter  %s\nfile:\n%s", dir, k, v, nv, after)
			}
		}
		// Trusted list: valid JSON, Clean+NFC(dir) exactly once (counting
		// Clean+NFC-equal entries), existing string entries preserved.
		raw, ok := got["trustedWorkspaces"]
		if !ok {
			t.Fatalf("trustAgyWorkspace(%q) dropped trustedWorkspaces:\n%s", dir, after)
		}
		var list []json.RawMessage
		if uerr := json.Unmarshal(raw, &list); uerr != nil {
			t.Fatalf("trustAgyWorkspace(%q) produced non-list trustedWorkspaces (%v):\n%s", dir, uerr, after)
		}
		cleanDir := norm.NFC.String(filepath.Clean(dir))
		count := 0
		for _, e := range list {
			if len(e) == 0 || e[0] != '"' {
				continue
			}
			var s string
			if json.Unmarshal(e, &s) != nil {
				continue
			}
			if norm.NFC.String(filepath.Clean(s)) == cleanDir {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("trustAgyWorkspace(%q): cleanDir %q appears %d times, want 1:\n%s", dir, cleanDir, count, after)
		}
		// Rerun is byte-identical: dedup holds across the persistence
		// boundary, not just in the first rewrite.
		if err := trustAgyWorkspace(t.Context(), dir); err != nil {
			t.Fatalf("rerun trustAgyWorkspace(%q): %v", dir, err)
		}
		again, _ := os.ReadFile(path)
		if !bytes.Equal(again, after) {
			t.Fatalf("rerun trustAgyWorkspace(%q) changed settings:\nfirst  %s\nsecond %s", dir, after, again)
		}
	})
}
