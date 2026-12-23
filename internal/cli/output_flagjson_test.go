package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// A FlagSet command's parse error under -o json is one envelope line naming the flag:
// the flag package's prose usage block would be a second, unparseable line on stderr.
func TestFlagParseErrorJSONEnvelope(t *testing.T) {
	st := session.Store{Dir: t.TempDir()}
	for _, args := range [][]string{
		{"-o", "json", "wait", "--bogus"},
		{"-o", "json", "rm", "--bogus"},
		{"-o", "json", "update", "--bogus"},
		{"-o", "json", "wait", "--interval", "xyz"},
	} {
		out, errOut, code := runJSON(t, st, args...)
		var env struct {
			Error struct{ Kind, Message string }
		}
		if json.Unmarshal([]byte(errOut), &env) != nil || strings.Count(errOut, "\n") != 1 {
			t.Fatalf("%v: stderr %q is not one envelope line", args, errOut)
		}
		if env.Error.Kind != kindUsage || code != 2 || out != "" {
			t.Errorf("%v: kind %q exit %d stdout %q, want usage and exit 2", args, env.Error.Kind, code, out)
		}
		if !strings.Contains(env.Error.Message, "bogus") && !strings.Contains(env.Error.Message, "--interval") {
			t.Errorf("%v: message %q does not name the flag", args, env.Error.Message)
		}
	}
	// Text mode prints one line that names the flag and the command's help.
	if _, errOut, code := runJSON(t, st, "wait", "--bogus"); !strings.Contains(errOut, "unknown flag --bogus (see sortie wait --help)") || code != 2 {
		t.Errorf("text mode wait --bogus: stderr %q exit %d", errOut, code)
	}
}

// A global -o/--output after the command names itself and where it goes, on every command it is
// misplaced on; where it is operand data (ssh's remote words, run's profile arguments) it stays data.
func TestMisplacedGlobalOutput(t *testing.T) {
	st := session.Store{Dir: t.TempDir()}
	for _, args := range [][]string{
		{"ls", "-o", "json"},
		{"ls", "--output=json"},
		{"list", "-o=json"},
		{"status", "-o", "json", "0101-000000"},
		{"rm", "--force", "-o", "json"},
		{"rm", "--force", "0101-000000", "-o", "json"},
		{"wait", "-o", "json"},
		{"wait", "--interval", "1m", "-o", "json"},
		{"status", "0101-000000", "-o", "json"},
		{"update", "-c", "-o", "json"},
		{"run", "--detach", "-o", "json"},
		{"doctor", "-o", "json"},
		{"version", "-o", "json"},
		{"schema", "-o", "json"},
		{"help", "-o", "json"},
		{"ssh", "-o", "json"},
		{"prune", "--output", "json"},
	} {
		out, errOut, code := runJSON(t, st, args...)
		if code != 2 || out != "" || !strings.Contains(errOut, "is a global flag") ||
			!strings.Contains(errOut, "before the command") {
			t.Errorf("%v: exit %d stdout %q stderr %q, want a usage error naming the misplaced global flag", args, code, out, errOut)
		}
	}
	// Data positions: ssh passes everything after the ID to the machine, run everything after PROFILE.
	for _, args := range [][]string{
		{"ssh", "0101-000000", "-o", "json"},
		{"run", "--detach", "gauntlet", "-o", "json"},
		{"run", "--detach", "--", "gauntlet", "-o", "json"},
		{"inspect", "--format", "--output={{.ID}}", "0101-000000"},
		{"ps", "--format", "-o={{.ID}}"},
	} {
		_, errOut, _ := runJSON(t, st, args...)
		if strings.Contains(errOut, "is a global flag") {
			t.Errorf("%v: late flag treated as misplaced global flag: %q", args, errOut)
		}
	}
}

// schema narrows on every command the binary accepts, including ls's list alias.
func TestSchemaNarrowingAlias(t *testing.T) {
	st := session.Store{Dir: t.TempDir()}
	lscmd, _, code := runJSON(t, st, "schema", "ls")
	if code != 0 {
		t.Fatalf("schema ls: exit %d", code)
	}
	out, errOut, code := runJSON(t, st, "schema", "list")
	if code != 0 || errOut != "" || out != lscmd {
		t.Errorf("schema list: exit %d stderr %q, want ls's entry exactly", code, errOut)
	}
	if !strings.Contains(out, `"name":"ls"`) {
		t.Errorf("schema list: %q does not contain ls's entry", out)
	}
}
