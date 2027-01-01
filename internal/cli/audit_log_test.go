package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

const auditID = "20270101-000001"

// auditApp returns an App with one session, "worker", and the time it starts at.
func auditApp(t *testing.T) (a *App, run func(args ...string) int, out, stderr interface{ String() string }, now *time.Time) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("SORTIE_ACTOR", "tester")
	a, o, e := emptyApp(t)
	clock := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	a.Now = func() time.Time { return clock }
	a.Version = "1.2.3"
	if err := a.Store.SaveNew(&session.Session{ID: auditID, Name: "worker", Backend: "ssh", Profile: "bench", Created: clock}); err != nil {
		t.Fatal(err)
	}
	return a, func(args ...string) int {
		o.Reset()
		e.Reset()
		end := a.auditCommand(args)
		code := a.exit(t.Context(), a.dispatch(t.Context(), args), nil)
		end(code)
		a.audit, a.json = nil, false
		return code
	}, o, e, &clock
}

func auditLines(t *testing.T, a *App) []auditEntry {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(a.Store.Dir, "audit", "*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var entries []auditEntry
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(b)) {
			var e auditEntry
			if err := json.Unmarshal([]byte(line), &e); err != nil {
				t.Fatalf("line %q: %v", line, err)
			}
			entries = append(entries, e)
		}
	}
	return entries
}

func TestAuditLogsStartActionAndEnd(t *testing.T) {
	a, run, _, _, _ := auditApp(t)
	if code := run("rename", "worker", "box"); code != 0 {
		t.Fatalf("rename = %d", code)
	}
	got := auditLines(t, a)
	if len(got) != 2 || got[0].Kind != "start" || got[1].Kind != "end" || got[0].Run != got[1].Run {
		t.Fatalf("lines = %+v", got)
	}
	e := got[1]
	if e.Command != "rename" || !slices.Equal(e.Args, []string{"worker", "box"}) || e.Actor != "tester" || e.Version != "1.2.3" || e.PID != os.Getpid() ||
		e.ExitCode == nil || *e.ExitCode != 0 || e.DurationMS == nil || !slices.Equal(e.Sessions, []string{auditID}) {
		t.Errorf("end = %+v", e)
	}
	// A failure keeps its kind, and the exit status.
	if code := run("rename", "nope", "box"); code == 0 {
		t.Fatal("rename of a missing session succeeded")
	}
	if e = auditLines(t, a)[3]; *e.ExitCode == 0 || e.ErrorKind != kindNotFound {
		t.Errorf("failed end = %+v", e)
	}
	// A session found by name counts as used, also when the command then fails.
	run("exec", "worker")
	run("exec", "box")
	if got = auditLines(t, a); got[len(got)-1].ExitCode == nil || !slices.Equal(got[len(got)-1].Sessions, []string{auditID}) {
		t.Errorf("exec = %+v", got[len(got)-1])
	}
	seen := len(got)
	// What a command does to a session is logged between its start and end.
	end := a.startAudit("rm", nil, false)
	a.record(&session.Session{ID: auditID, Backend: "ssh", Profile: "bench"}, "removed", nil)
	end(0)
	got = auditLines(t, a)[seen:]
	if len(got) != 3 || got[1].Kind != "action" || got[1].Action != "removed" || got[1].Session != auditID || got[1].Run != got[0].Run || !slices.Equal(got[2].Sessions, []string{auditID}) {
		t.Errorf("rm = %+v", got)
	}
}

func TestAuditReadsWriteOneLineAndHelpNone(t *testing.T) {
	a, run, _, _, _ := auditApp(t)
	for _, args := range [][]string{{"help"}, {"version"}, {"--version"}, {"schema"}, {"rm", "--help"}, {"completion", "bash"}, {}, {"-o", "json", "version"}, {"--bogus"}} {
		run(args...)
	}
	if got := auditLines(t, a); len(got) != 0 {
		t.Errorf("logged %+v", got)
	}
	run("-o", "json", "history", "worker")
	if got := auditLines(t, a); len(got) != 1 || got[0].Kind != "end" || !got[0].ReadOnly || got[0].Command != "history" {
		t.Errorf("history logged %+v", got)
	}
	run("list")
	if got := auditLines(t, a); len(got) != 2 || got[1].Command != "ls" {
		t.Errorf("list logged %+v", got)
	}
}

func TestAuditArgsHideValues(t *testing.T) {
	for _, tt := range []struct{ line, want string }{
		{"run|-d|-e|A=S3CRET|--env=B=S3CRET|-e|PLAIN|--provider-opt|token=S3CRET|shell|S3CRET|--flag=S3CRET", "-d|-e|A=[hidden]|--env=B=[hidden]|-e|PLAIN|--provider-opt|token=[hidden]|shell|[2 hidden]"},
		{"run|--message|S3CRET|--setup=S3CRET|--image|https://u:S3CRET@h/i|--parallel|3|shell", "--message|[hidden]|--setup=[hidden]|--image|[hidden]|--parallel|3|shell"},
		{"run|-eA=S3CRET|shell", "[2 hidden]"},
		{"exec|-it|worker|bash|-c|S3CRET", "-it|worker|bash|[2 hidden]"},
		{"exec|worker|--|T=S3CRET|env", "worker|--|[2 hidden]"},
		{"exec|worker|T=S3CRET env", "worker|[1 hidden]"},
		{"exec|--|T=S3CRET|env", "--|[2 hidden]"},
		{"exec|--|env|T=S3CRET", "--|env|[1 hidden]"},
		{"exec|T=S3CRET|env", "[hidden]|env"},
		{"ssh|worker|psql|postgres://u:S3CRET@h", "worker|psql|[1 hidden]"},
		{"batch|exec|--label|role=web|--yes|--|env|T=S3CRET", "exec|--label|role=web|--yes|--|env|[1 hidden]"},
		{"rm|--bogus|S3CRET", "[2 hidden]"},
		{"rm|a|b|--force", "a|b|--force"},
		{"ls|S3CRET", "[1 hidden]"},
		{"cp|./a|worker:/b\nc", "./a|worker:/b c"},
		{"compose|scale|web=3|--dry-run", "scale|web=3|--dry-run"},
	} {
		args := strings.Split(tt.line, "|")
		got := auditArgs(schemaCommands[schemaIndex(args[0])], args[1:])
		if s := strings.Join(got, "|"); s != tt.want || strings.Contains(s, "S3CRET") {
			t.Errorf("%q logged as %q, want %q", tt.line, s, tt.want)
		}
	}
	many := slices.Repeat([]string{"x"}, 500)
	if got := auditArgs(schemaCommands[schemaIndex("rm")], many); len(got) != maxAuditArgs+1 || got[maxAuditArgs] != "[436 more]" {
		t.Errorf("500 IDs logged as %d values, last %q", len(got), got[len(got)-1])
	}
}

// Every string argument needs a decision on whether its value may be logged.
func TestAuditValuesCoverEveryArgument(t *testing.T) {
	used := map[string]bool{}
	for _, c := range schemaCommands {
		for _, arg := range c.Args {
			if !strings.HasPrefix(arg.Type, "string") && arg.Type != "path" {
				continue
			}
			used[arg.Name] = true
			if auditValues[arg.Name] == "" {
				t.Errorf("sortie %s: add %s to auditValues", c.Name, arg.Name)
			}
		}
	}
	for name := range auditValues {
		if !used[name] {
			t.Errorf("auditValues has %s, which no command takes", name)
		}
	}
}

func TestAuditListing(t *testing.T) {
	a, run, out, stderr, now := auditApp(t)
	run("rename", "worker", "box")
	*now = now.Add(time.Minute)
	run("history")
	run("rename", "nope", "x")
	end := a.startAudit("stop", []string{"box"}, false)
	a.record(&session.Session{ID: auditID, Backend: "ssh", Profile: "bench"}, "stop", nil)
	_ = end // killed before its end
	a.audit = nil
	commands := func(args ...string) []string {
		t.Helper()
		if code := run(append([]string{"-o", "json", "audit"}, args...)...); code != 0 {
			t.Fatalf("audit %v = %d, %s", args, code, stderr)
		}
		var doc struct{ Items []auditItem }
		if err := json.Unmarshal([]byte(out.String()), &doc); err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, it := range doc.Items {
			names = append(names, it.Command+" "+strings.Join(it.Args, " "))
		}
		return names
	}
	for _, tt := range []struct {
		args []string
		want []string
	}{
		{nil, []string{"rename worker box", "rename nope x", "stop box"}},
		{[]string{"--failed"}, []string{"rename nope x"}},
		{[]string{"box"}, []string{"rename worker box", "stop box"}},
		{[]string{auditID}, []string{"rename worker box", "stop box"}},
		{[]string{"--since", "30s"}, []string{"rename nope x", "stop box"}},
	} {
		if got := commands(tt.args...); !slices.Equal(got, tt.want) {
			t.Errorf("audit %v = %q, want %q", tt.args, got, tt.want)
		}
	}
	if got := commands("-a"); len(got) < 4 || !slices.Contains(got, "history ") {
		t.Errorf("audit -a = %q", got)
	}
	run("audit", "box")
	if s := out.String(); !strings.Contains(s, "no end recorded") || !strings.Contains(s, "  stop\n") || !strings.Contains(s, "tester") {
		t.Errorf("audit box:\n%s", s)
	}
	*now = now.Add(48 * time.Hour)
	if run("audit"); out.String() != "" || !strings.Contains(stderr.String(), "no matching commands in the last 24h ") {
		t.Errorf("empty audit: %q, %q", out, stderr)
	}
	if got := commands("--since", "3d"); len(got) != 3 {
		t.Errorf("audit --since 3d = %q", got)
	}
}

func TestAuditSkipsDamagedLines(t *testing.T) {
	a, run, out, stderr, _ := auditApp(t)
	run("rename", "worker", "box")
	path := filepath.Join(a.Store.Dir, "audit", "2027-01-01.jsonl")
	if err := appendLine(path, []byte("{\"time\":\"2027\n\n[]\n")); err != nil {
		t.Fatal(err)
	}
	run("rename", "box", "worker")
	if code := run("audit"); code != 0 || strings.Count(out.String(), "rename") != 2 || !strings.Contains(stderr.String(), "skipped 2 damaged") {
		t.Errorf("audit = %d\n%s%s", code, out, stderr)
	}
}

func TestAuditFailureKeepsTheCommand(t *testing.T) {
	a, run, _, stderr, _ := auditApp(t)
	if err := os.WriteFile(filepath.Join(a.Store.Dir, "audit"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if code := run("rename", "worker", "box"); code != 0 || strings.Count(stderr.String(), "could not write the audit log") != 1 {
		t.Errorf("rename = %d, %q", code, stderr)
	}
}

// Parallel processes append to one file, each through its own descriptor.
func TestAuditParallelWrites(t *testing.T) {
	a, _, _, _, _ := auditApp(t)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			b := &App{Store: a.Store, Err: os.Stderr, Now: a.Now}
			for range 20 {
				b.startAudit("rm", slices.Repeat([]string{strings.Repeat("x", 100)}, 60), false)(0)
			}
		})
	}
	wg.Wait()
	if got := auditLines(t, a); len(got) != 640 {
		t.Errorf("%d lines, want 640", len(got))
	}
}

func TestAuditGroups(t *testing.T) {
	a, run, out, stderr, now := auditApp(t)
	const other = "20270101-000002"
	s := func(id string) *session.Session { return &session.Session{ID: id, Backend: "ssh", Profile: "bench"} }
	command := func(actor, name string, code int, took time.Duration, actions ...string) {
		t.Setenv("SORTIE_ACTOR", actor)
		end := a.startAudit(name, nil, false)
		for i, id := range []string{auditID, other}[:min(2, len(actions))] {
			a.record(s(id), actions[i], nil)
		}
		*now = now.Add(took)
		if code >= 0 {
			end(code)
		}
		a.audit = nil
	}
	command("ann", "compose", 0, time.Minute, "started", "started")
	command("bob", "stop", 1, time.Second)
	*now = now.Add(24 * time.Hour)
	command("bob", "batch", 0, time.Second, "removed", "removed")
	command("bob", "stop", -1, 0, "stop")
	group := func(args ...string) []auditGroup {
		t.Helper()
		if code := run(append([]string{"-o", "json", "audit", "--since", "3d", "--by"}, args...)...); code != 0 {
			t.Fatalf("audit --by %v = %d, %s", args, code, stderr)
		}
		var doc struct {
			Items  []auditItem
			Groups []auditGroup
		}
		if err := json.Unmarshal([]byte(out.String()), &doc); err != nil || len(doc.Items) != 0 {
			t.Fatalf("%s: %v", out, err)
		}
		return doc.Groups
	}
	for _, tt := range []struct {
		args []string
		want []auditGroup
	}{
		{[]string{"actor"}, []auditGroup{{"bob", 3, 1, 1, 0, 2, 2000}, {"ann", 1, 0, 0, 2, 0, 60000}}},
		{[]string{"command"}, []auditGroup{{"stop", 2, 1, 1, 0, 0, 1000}, {"batch", 1, 0, 0, 0, 2, 1000}, {"compose", 1, 0, 0, 2, 0, 60000}}},
		{[]string{"day"}, []auditGroup{{"2027-01-01", 2, 1, 0, 2, 0, 61000}, {"2027-01-02", 2, 0, 1, 0, 2, 1000}}},
		{[]string{"session"}, []auditGroup{{auditID, 3, 0, 1, 1, 1, 61000}, {other, 2, 0, 0, 1, 1, 61000}}},
		{[]string{"session", other}, []auditGroup{{other, 2, 0, 0, 1, 1, 61000}}},
		{[]string{"actor", "--failed"}, []auditGroup{{"bob", 1, 1, 0, 0, 0, 1000}}},
	} {
		if got := group(tt.args...); !slices.Equal(got, tt.want) {
			t.Errorf("audit --by %v = %+v, want %+v", tt.args, got, tt.want)
		}
	}
	if run("audit", "--since", "3d", "--by", "actor"); !strings.Contains(out.String(), "NO END") || !strings.Contains(out.String(), "ann") {
		t.Errorf("audit --by actor:\n%s", out)
	}
	for _, key := range []string{"", "sesion"} {
		if code := run("audit", "--by", key); code != 2 || !strings.Contains(stderr.String(), "--by expects actor, command, session or day") {
			t.Errorf("audit --by %q = %d, %s", key, code, stderr)
		}
	}
}
