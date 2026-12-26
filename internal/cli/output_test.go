package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

// runJSON runs one command line through dispatch and Main's exit path, returning stdout, stderr
// and the exit status.
func runJSON(t *testing.T, st session.Store, args ...string) (string, string, int) {
	t.Helper()
	out, errb := &bytes.Buffer{}, &bytes.Buffer{}
	app := &App{Version: "v9.9.9", Out: out, Err: errb, Store: st}
	ctx := context.Background()
	code := app.exit(ctx, app.dispatch(ctx, args), nil)
	return out.String(), errb.String(), code
}

// schemaFor returns the named command's schema entry.
func schemaFor(t *testing.T, name string) schemaCommand {
	t.Helper()
	for _, c := range schemaCommands {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no schema entry for %s", name)
	return schemaCommand{}
}

func fieldNames(fields []schemaField) []string {
	names := make([]string, len(fields))
	for i, f := range fields {
		names[i] = f.Name
	}
	slices.Sort(names)
	return names
}

func keys(m map[string]json.RawMessage) []string { return slices.Sorted(maps.Keys(m)) }

// The JSON a command prints has exactly the fields its schema entry declares.
func TestJSONOutputMatchesSchema(t *testing.T) {
	st := session.Store{Dir: t.TempDir()}
	if err := st.Save(&session.Session{ID: "1207-155553", Backend: "ssh", Repo: "o/r", Branch: "main",
		Created: time.Now(), SortieVersion: "0.13.0"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"version", "schema"} {
		out, errOut, code := runJSON(t, st, "-o", "json", name)
		var doc map[string]json.RawMessage
		if code != 0 || errOut != "" || json.Unmarshal([]byte(out), &doc) != nil {
			t.Fatalf("%s: exit %d, stdout %q, stderr %q", name, code, out, errOut)
		}
		if got, want := keys(doc), fieldNames(schemaFor(t, name).OutputFields); !slices.Equal(got, want) {
			t.Errorf("%s fields %v, schema declares %v", name, got, want)
		}
	}
	out, _, code := runJSON(t, st, "--output=json", "ls")
	var ls struct{ Items []map[string]json.RawMessage }
	if code != 0 || json.Unmarshal([]byte(out), &ls) != nil || len(ls.Items) != 1 {
		t.Fatalf("ls: exit %d, stdout %q", code, out)
	}
	if got, want := keys(ls.Items[0]), fieldNames(schemaFor(t, "ls").OutputFields[0].Items.Fields); !slices.Equal(got, want) {
		t.Errorf("ls item fields %v, schema declares %v", got, want)
	}
	if string(ls.Items[0]["gauntlet_version"]) != "null" || string(ls.Items[0]["profile"]) != `"gauntlet"` {
		t.Errorf("ls item %v: want null gauntlet_version and profile gauntlet", ls.Items[0])
	}
}

// Under -o json a failure prints nothing but the error envelope on stderr, with the kind's exit
// code; text mode keeps the plain message.
func TestErrorEnvelope(t *testing.T) {
	st := session.Store{Dir: t.TempDir()}
	for _, tc := range []struct {
		args []string
		kind string
		code int
	}{
		{[]string{"-o", "json", "bogus"}, kindUsage, 2},
		{[]string{"-o", "json", "", "rm"}, kindUsage, 2}, // a script's unset "$COMMAND"
		{[]string{"-o", "json", "status", "0101-000000"}, kindNotFound, 1},
		{[]string{"-o", "json", "ls", "extra"}, kindUsage, 2},
		{[]string{"-o", "json", "schema", "nope"}, kindUsage, 2},
	} {
		out, errOut, code := runJSON(t, st, tc.args...)
		var env struct {
			Error struct{ Kind, Message string }
		}
		if json.Unmarshal([]byte(errOut), &env) != nil || strings.Count(errOut, "\n") != 1 {
			t.Fatalf("%v: stderr %q is not one envelope line", tc.args, errOut)
		}
		if env.Error.Kind != tc.kind || env.Error.Message == "" || code != tc.code || out != "" {
			t.Errorf("%v: kind %q message %q exit %d stdout %q, want kind %s exit %d", tc.args,
				env.Error.Kind, env.Error.Message, code, out, tc.kind, tc.code)
		}
	}
	if _, errOut, code := runJSON(t, st, "status", "0101-000000"); errOut != "sortie: no session 0101-000000\n" || code != 1 {
		t.Errorf("text mode: stderr %q exit %d", errOut, code)
	}
	if _, errOut, code := runJSON(t, st, "-o", "yaml", "ls"); !strings.Contains(errOut, "auto, text or json") || code != 2 {
		t.Errorf("-o yaml: stderr %q exit %d", errOut, code)
	}
}

// Every command dispatch knows has a schema entry, and the entries follow clispec's rules.
func TestSchemaEntries(t *testing.T) {
	want := []string{"help", "logs", "rm", "update", "upgrade", "wait"} // FlagSet commands and help have no cmdUsage entry
	for name := range cmdUsage {
		want = append(want, name)
	}
	slices.Sort(want)
	var got []string
	kinds := map[string]int{}
	used := map[string]bool{}
	for _, k := range errorKinds {
		kinds[k.Kind] = k.ExitCode
	}
	for _, c := range schemaCommands {
		got = append(got, c.Name)
		aliases, _ := c.Extensions["x-aliases"].([]string)
		got = append(got, aliases...)
		for _, alias := range aliases {
			out, _, code := runJSON(t, session.Store{Dir: t.TempDir()}, "schema", alias)
			if code != 0 || !strings.Contains(out, `"name":"`+c.Name+`"`) {
				t.Errorf("schema %s: expected %s", alias, c.Name)
			}
		}
		// Main reports these for any command: a bad flag or argument, a failed
		// stdout write, an interrupt, any other failure.
		for _, k := range []string{kindUsage, kindIO, kindInterrupted, kindInternal} {
			if !slices.Contains(c.Errors, k) {
				t.Errorf("%s: every command can report %s, but the entry omits it", c.Name, k)
			}
		}
		switch c.OutputKind {
		case "data":
			if c.Cardinality == "" || len(c.OutputFields) == 0 || c.MediaType != "" {
				t.Errorf("%s: data needs cardinality and output_fields, no media_type", c.Name)
			}
		case "stream":
			if c.Cardinality != "" || len(c.OutputFields) == 0 || c.MediaType != "" {
				t.Errorf("%s: stream needs record fields only", c.Name)
			}
		case "opaque":
			if c.MediaType == "" || c.Cardinality != "" || len(c.OutputFields) != 0 {
				t.Errorf("%s: opaque needs media_type, no cardinality or output_fields", c.Name)
			}
		default:
			t.Errorf("%s: output_kind %q", c.Name, c.OutputKind)
		}
		if c.Effects == "non_idempotent" && c.Extensions["x-idempotency"] == nil {
			t.Errorf("%s: non_idempotent without a documented reason", c.Name)
		}
		for _, k := range c.Errors {
			if _, ok := kinds[k]; !ok {
				t.Errorf("%s: undeclared error kind %s", c.Name, k)
			}
			used[k] = true
		}
		if c.RequiresTTY && !slices.Contains(c.Errors, kindTTYRequired) {
			t.Errorf("%s: requires_tty without tty_required", c.Name)
		}
		if out, _, code := runJSON(t, session.Store{Dir: t.TempDir()}, c.Name, "--help"); code != 0 || out == "" {
			t.Errorf("%s --help: exit %d", c.Name, code)
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("schema commands %v, dispatch commands %v", got, want)
	}
	// A registered kind no command lists is invisible to a client reading the
	// document one command at a time.
	for kind := range kinds {
		if !used[kind] {
			t.Errorf("error kind %s is registered but no command declares it", kind)
		}
	}
	for code := range maps.Values(kinds) {
		if code == exitUpdateAvailable {
			t.Errorf("outcome code %d is also an error code", code)
		}
	}
}

// The document names every command whose exit status is the remote command's.
func TestSchemaNamesRemoteExitStatus(t *testing.T) {
	out, _, code := runJSON(t, session.Store{Dir: t.TempDir()}, "schema")
	var doc schemaDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil || code != 0 {
		t.Fatalf("schema: exit %d, %v", code, err)
	}
	text, _ := doc.Extensions["x-remote-exit-status"].(string)
	for _, c := range doc.Commands {
		if (c.Extensions["x-remote-exit-status"] == true || c.Extensions["x-managed-output"] != nil) && !slices.Contains(strings.FieldsFunc(text, func(r rune) bool { return r == ' ' || r == ',' }), c.Name) {
			t.Errorf("%q does not name %s", text, c.Name)
		}
	}
}

func TestProfilesJSON(t *testing.T) {
	out, stderr, code := runJSON(t, session.Store{}, "-o", "json", "profiles")
	var doc struct{ Items []map[string]json.RawMessage }
	if code != 0 || stderr != "" || json.Unmarshal([]byte(out), &doc) != nil || len(doc.Items) != len(launchProfiles()) {
		t.Fatalf("profiles: %d %s %s", code, out, stderr)
	}
	fields := fieldNames(schemaFor(t, "profiles").OutputFields[0].Items.Fields)
	for i, name := range launchProfiles() {
		row := doc.Items[i]
		if !slices.Equal(keys(row), fields) || string(row["name"]) != `"`+name+`"` {
			t.Fatalf("bad profile %s: %s", name, out)
		}
		for key, want := range map[string][]string{"required": profileEnvs[name].required, "paired": profileEnvs[name].paired} {
			var got []string
			if json.Unmarshal(row[key], &got) != nil || got == nil || !slices.Equal(got, want) {
				t.Errorf("%s %s = %s", name, key, row[key])
			}
		}
	}
}

// Ctrl-C reaches exit as whatever the interrupted step returned, "signal: killed" from a child
// process: the status is still 130, the message stays, and a finished command keeps its status.
func TestExitAfterInterrupt(t *testing.T) {
	live := t.Context()
	interrupted, cancel := context.WithCancel(live)
	child := exec.CommandContext(interrupted, "sleep", "60")
	if err := child.Start(); err != nil {
		t.Skip(err)
	}
	cancel()
	killed := fmt.Errorf("git fetch: %w", child.Wait())
	if errors.Is(killed, context.Canceled) {
		t.Fatalf("killed child = %v, want its exit state", killed)
	}
	expired, stop := context.WithTimeout(live, 0)
	defer stop()
	full := errors.New("disk full")
	for _, tt := range []struct {
		name string
		ctx  context.Context
		err  error
		code int
		want string
	}{
		{"killed child", interrupted, killed, 130, `"interrupted","message":"` + killed.Error() + `"`},
		{"failure beside the interrupt", interrupted, errors.Join(killed, full), 130, killed.Error() + "; disk full"},
		{"cancelled call", interrupted, context.Canceled, 130, `"interrupted","message":"interrupted"`},
		{"finished remote command", interrupted, exitCode(3), 3, ""},
		{"usage", interrupted, usageErrf("bad"), 2, `"usage"`},
		{"not found", interrupted, session.NotFoundError{}, 1, `"not_found"`},
		{"timeout", interrupted, withKind(kindTimeout, full), 124, `"timeout"`},
		{"killed without an interrupt", live, killed, 1, `"internal"`},
		{"killed at a deadline", expired, killed, 1, `"internal"`},
	} {
		var stderr bytes.Buffer
		a := &App{Out: io.Discard, Err: &stderr, json: true}
		if code := a.exit(tt.ctx, tt.err, nil); code != tt.code || !strings.Contains(stderr.String(), tt.want) || tt.want == "" && stderr.Len() > 0 {
			t.Errorf("%s: exit %d, stderr %q; want %d, %q", tt.name, code, stderr.String(), tt.code, tt.want)
		}
	}
}
