package backend

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// Legacy terminal removal must preserve user settings and converge.
func FuzzWithBootTerminal(f *testing.F) {
	for _, s := range []string{
		``,
		`{}`,
		`null`,
		`{"install":"make deps"}`,
		`{"start":"make up","terminals":[{"name":"db","command":"pg_ctl start"}]}`,
		`{"start":"` + bootStart + `","terminals":[{"name":"` + bootTerminal + `","command":"old"}]}`,
		`{"terminals":[{"name":"` + bootTerminal + `","command":"old"},{"name":"db","command":"x"},{"name":"` + bootTerminal + `","command":"older"}]}`,
		`{"terminals":[{"name":1},{"command":"noname"},null,{},[]]}`,
		`{"terminals":"x"}`,
		`{"terminals":[1,"x"]}`,
		`[1]`,
		`"text"`,
		`42`,
		`{bad`,
		`{"terminals":[]}`,
		`{"big":9007199254740993,"nested":{"a":[1,2.5,null,true]},"start":42}`,
		`{"start":"` + bootStart + `","terminals":[{"name":"db"}]}`,
		`{"start":"a&b"}`,
		`{"terminals":[{"name":"` + bootTerminal + `-0123abcd","command":"boot"},{"name":"a&b"}]}`,
		"{\"install\":\"caf\\u00e9\",\"terminals\":[{\"name\":\"caf\\u00e9\"}]}",
	} {
		f.Add([]byte(s))
	}
	f.Add([]byte("\xff"))
	f.Fuzz(func(t *testing.T, envJSON []byte) {
		if len(envJSON) > 4096 {
			return
		}
		if !utf8.Valid(envJSON) {
			_, _ = launchEnvironment(string(envJSON), false, "", "", dropAllBoot)
			return
		}
		// Malformed envJSON must refuse with an empty result, never panic
		// or emit a half-write.
		out, err := launchEnvironment(string(envJSON), false, "", "", dropAllBoot)
		// Independent classification: blank or a JSON object; terminals,
		// when present and not null, a list of objects.
		var obj map[string]json.RawMessage
		bad := false
		if strings.TrimSpace(string(envJSON)) != "" {
			if uerr := json.Unmarshal(envJSON, &obj); uerr != nil || obj == nil && !bytes.Equal(bytes.TrimSpace(envJSON), []byte("null")) {
				// `null` unmarshals to a nil map without error (the splice
				// treats it as empty); any other non-object (array, string,
				// number) errors into a map target and must refuse.
				if uerr != nil {
					bad = true
				} else if !bytes.Equal(bytes.TrimSpace(envJSON), []byte("null")) {
					bad = true
				}
			}
		}
		var terms []map[string]json.RawMessage
		if !bad && obj != nil {
			if raw, ok := obj["terminals"]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
				if uerr := json.Unmarshal(raw, &terms); uerr != nil {
					bad = true
				}
			}
		}
		if bad {
			if err == nil {
				t.Fatalf("launchEnvironment(%q) = %q, want error for malformed environment", envJSON, out)
			}
			if out != "" {
				t.Fatalf("launchEnvironment(%q) returned %q with error %v, want empty", envJSON, out, err)
			}
			return
		}
		if err != nil {
			t.Fatalf("launchEnvironment(%q): %v", envJSON, err)
		}
		// Output must be valid JSON with the splice applied.
		var got map[string]json.RawMessage
		if uerr := json.Unmarshal([]byte(out), &got); uerr != nil {
			t.Fatalf("launchEnvironment(%q) produced undecodable output (%v):\n%s", envJSON, uerr, out)
		}
		// Every other key keeps its exact JSON value.
		for k, v := range obj {
			if k == "terminals" || k == "start" {
				continue
			}
			nv, ok := got[k]
			if !ok {
				t.Fatalf("launchEnvironment(%q) dropped key %q:\n%s", envJSON, k, out)
			}
			var want, have any
			if uerr := json.Unmarshal(v, &want); uerr != nil {
				t.Fatalf("oracle: input key %q does not decode: %v", k, uerr)
			}
			if uerr := json.Unmarshal(nv, &have); uerr != nil || !reflect.DeepEqual(want, have) {
				t.Fatalf("launchEnvironment(%q) changed key %q: want %s got %s (%v)", envJSON, k, v, nv, uerr)
			}
		}
		rawStart, hadStart := obj["start"]
		gotStart, hasStart := got["start"]
		var start string
		if hadStart && json.Unmarshal(rawStart, &start) == nil && (start == bootStart || start == legacyBootStart) {
			if hasStart {
				t.Fatalf("launchEnvironment(%q): boot start not removed: %s", envJSON, gotStart)
			}
		} else {
			if hadStart != hasStart || (hadStart && !sameJSON(string(rawStart), string(gotStart))) {
				t.Fatalf("launchEnvironment(%q): start changed: had %s present=%v, got %s present=%v", envJSON, rawStart, hadStart, gotStart, hasStart)
			}
		}
		var kept []map[string]json.RawMessage
		for _, term := range terms {
			var name string
			if json.Unmarshal(term["name"], &name) == nil && bootTerminalPattern.MatchString(name) {
				continue
			}
			kept = append(kept, term)
		}
		var gotTerms []map[string]json.RawMessage
		if raw, ok := got["terminals"]; !ok {
			t.Fatalf("launchEnvironment(%q) dropped terminals:\n%s", envJSON, out)
		} else if uerr := json.Unmarshal(raw, &gotTerms); uerr != nil {
			t.Fatalf("launchEnvironment(%q) produced non-list terminals (%v):\n%s", envJSON, uerr, out)
		}
		if len(gotTerms) != len(kept) {
			t.Fatal("wrong terminal count")
		}
		for i, term := range kept {
			want, _ := json.Marshal(term)
			have, _ := json.Marshal(gotTerms[i])
			if !sameJSON(string(want), string(have)) { // escapes such as \u0026 may differ
				t.Fatalf("launchEnvironment(%q): terminal %d changed: want %v got %v", envJSON, i, term, gotTerms[i])
			}
		}
		again, aerr := launchEnvironment(out, false, "", "", dropAllBoot)
		if aerr != nil {
			t.Fatalf("launchEnvironment rerun on own output (%q): %v", out, aerr)
		}
		var a, b any
		if json.Unmarshal([]byte(out), &a) != nil || json.Unmarshal([]byte(again), &b) != nil || !reflect.DeepEqual(a, b) {
			t.Fatalf("launchEnvironment(%q) not a fixed point:\nfirst  %s\nsecond %s", out, out, again)
		}
	})
}

func dropAllBoot(string) bool { return true }
