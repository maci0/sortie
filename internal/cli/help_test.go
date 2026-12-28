package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/maci0/sortie/internal/session"
)

// Commands whose help prints to stdout and returns nil, not an error.
func TestSubcommandHelp(t *testing.T) {
	for _, cmd := range []string{"attach", "logs", "status", "pull", "ssh", "ls", "list", "version", "wait", "rm", "update", "run", "doctor"} {
		app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
		if err := app.dispatch(context.Background(), []string{cmd, "--help"}); err != nil {
			t.Errorf("%s --help: %v", cmd, err)
		}
		if app.Out.(*bytes.Buffer).Len() == 0 {
			t.Errorf("%s --help: nothing on stdout (stderr %q)", cmd, app.Err.(*bytes.Buffer).String())
		}
	}
	for _, cmd := range []string{"wait", "rm", "update"} {
		app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
		if err := app.dispatch(context.Background(), []string{cmd, "-h"}); err != nil {
			t.Errorf("%s -h: %v", cmd, err)
		}
	}
	app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
	if err := app.dispatch(context.Background(), []string{"doctor", "--help"}); err != nil {
		t.Errorf("doctor --help: %v", err)
	}
	if !strings.Contains(app.Out.(*bytes.Buffer).String(), "Usage: sortie doctor") {
		t.Errorf("doctor --help: want usage on stdout, got %q", app.Out.(*bytes.Buffer).String())
	}
	// Top-level single-dash spellings: -help helps, -version prints.
	for _, args := range [][]string{{"-help"}, {"-version"}} {
		app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
		if err := app.dispatch(context.Background(), args); err != nil {
			t.Errorf("%v: %v", args, err)
		}
		if args[0] == "-version" && app.Out.(*bytes.Buffer).String() != "sortie test\n" {
			t.Errorf("-version: stdout = %q, want version line", app.Out.(*bytes.Buffer).String())
		}
	}
}

// Bad flags and extra arguments are usage errors (exit 2 via Main), not exit 1.
func TestUsageErrors(t *testing.T) {
	cases := [][]string{
		{"wait", "--bogus"},
		{"wait", "--interval", "xyz", "someid"},
		{"wait", "--interval", "-1s", "someid"},
		{"wait", "--interval", "1m", "a", "b"},
		{"rm", "--bogus"},
		{"rm", "a", "bad!"},
		{"rm", ""},
		{"stop", "a", "bad!"},
		{"rm", "--all", "extra"},
		{"update", "--bogus"},
		{"update", "extra"},
		{"ls", "extra"},
		{"ls", "--bogus"},
		{"list", "--bogus"},
		{"version", "extra"},
		{"status", "a", "b"},
		{"attach", "a", "b"},
		{"doctor", "extra"},
		{"doctor", "--bogus"},
		{"--bogus"},
		{"--backend"},
		{"--detach=yes"},
		{"--host=box"},
		{"help", "boguscmd"},
	}
	for _, args := range cases {
		app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
		err := app.dispatch(context.Background(), args)
		if _, ok := errors.AsType[usageError](err); !ok {
			t.Errorf("%q: err = %v (%T), want usageError", args, err, err)
		}
	}
}

// doctor -h/--help must not run checks.
func TestDoctorHelpNoChecks(t *testing.T) {
	// Single-dash -help (Go flag spelling) helps on hand-parsed commands too, and so does a help
	// flag after doctor's own flags.
	for _, args := range [][]string{
		{"doctor", "-help"}, {"ls", "-help"}, {"attach", "-help"}, {"ssh", "-help"}, {"version", "-help"},
		{"doctor", "--backend=ssh", "-h"}, {"doctor", "--backend=ssh", "--help"}, {"doctor", "--backend=ssh", "-help"},
	} {
		app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
		if err := app.dispatch(context.Background(), args); err != nil {
			t.Errorf("%v: %v", args, err)
		}
		if app.Out.(*bytes.Buffer).Len() == 0 {
			t.Errorf("%v: nothing on stdout", args)
		}
	}
	app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
	if err := app.dispatch(context.Background(), []string{"doctor", "--", "--help"}); err == nil {
		t.Error("doctor -- --help: want usage error, got nil")
	}
	// An ssh remote command's -h is remote data, never local help.
	app = &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
	if err := app.dispatch(context.Background(), []string{"ssh", "echo", "-h"}); err == nil {
		t.Error("ssh echo -h: want resolve error, got nil")
	}
	if strings.Contains(app.Out.(*bytes.Buffer).String(), "Usage:") {
		t.Errorf("ssh echo -h: printed local help instead of running the remote command")
	}

	for _, args := range [][]string{{"doctor", "-h"}, {"doctor", "--help"}, {"doctor", "--help"}} {
		app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
		if err := app.dispatch(context.Background(), args); err != nil {
			t.Errorf("%q: %v", args, err)
		}
		if strings.Contains(app.Out.(*bytes.Buffer).String(), "ok  ") {
			t.Errorf("%q printed checks:\n%s", args, app.Out.(*bytes.Buffer).String())
		}
	}
}

// Flag-parse errors print once, not twice (Main must not repeat parseFlagsErr output).
func TestFlagParseErrorPrintedOnce(t *testing.T) {
	for _, cmd := range []string{"wait", "rm", "update"} {
		out, errb := &bytes.Buffer{}, &bytes.Buffer{}
		app := &App{Version: "test", Out: out, Err: errb, Store: session.Store{Dir: t.TempDir()}}
		err := app.dispatch(context.Background(), []string{cmd, "--bogus"})
		app.exit(context.Background(), err, nil)
		if _, ok := errors.AsType[usageError](err); !ok {
			t.Fatalf("%s --bogus: err = %v, want usageError", cmd, err)
		}
		if n := strings.Count(errb.String(), "unknown flag --bogus"); n != 1 {
			t.Errorf("%s --bogus: flag error printed %d times", cmd, n)
		}
		if out.Len() != 0 {
			t.Errorf("%s --bogus: stdout not empty", cmd)
		}
	}
}

// Every per-command help path opens with its Usage line and prints on stdout, no line past textWidth.
func TestPerCommandHelpConsistent(t *testing.T) {
	for _, cmd := range commandNames {
		if cmd == "help" {
			continue
		}
		for _, args := range [][]string{{cmd, "--help"}, {cmd, "-h"}, {"help", cmd}} {
			app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
			if err := app.dispatch(context.Background(), args); err != nil {
				t.Errorf("%v: %v", args, err)
				continue
			}
			out := app.Out.(*bytes.Buffer).String()
			if !strings.HasPrefix(out, "Usage: sortie "+cmd) {
				t.Errorf("%v: help prefix wrong", args)
			}
			checkTextWidth(t, strings.Join(args, " "), out)
			if app.Err.(*bytes.Buffer).Len() != 0 {
				t.Errorf("%v: stderr not empty", args)
			}
		}
	}
}

func checkTextWidth(t *testing.T, what, text string) {
	t.Helper()
	for line := range strings.Lines(text) {
		line = strings.TrimSuffix(line, "\n")
		if n := utf8.RuneCountInString(line); n > textWidth {
			t.Errorf("%s: %d columns, want at most %d: %q", what, n, textWidth, line)
		}
		if line != strings.TrimRight(line, " ") {
			t.Errorf("%s: trailing space: %q", what, line)
		}
	}
}

// The global help and every topic keep to textWidth too.
func TestTopicHelpWidth(t *testing.T) {
	args := [][]string{{"help"}}
	for _, kind := range []string{"profile", "backend", "rendezvous"} {
		for _, name := range topicNames(kind) {
			args = append(args, []string{"help", kind, name})
		}
	}
	for _, args := range args {
		var out bytes.Buffer
		app := &App{Version: "test", Out: &out, Err: &out, Store: session.Store{Dir: t.TempDir()}}
		if err := app.dispatch(t.Context(), args); err != nil {
			t.Errorf("%v: %v", args, err)
		}
		checkTextWidth(t, strings.Join(args, " "), out.String())
	}
}

// Long flags render --name in FlagSet help and error usage (PrintDefaults'
// -name reads as a different flag); one-letter -c stays single-dash.
func TestFlagHelpDoubleDash(t *testing.T) {
	for _, cmd := range []string{"wait", "rm", "update"} {
		for _, args := range [][]string{{cmd, "--help"}, {cmd, "--bogus"}} {
			out, errb := &bytes.Buffer{}, &bytes.Buffer{}
			app := &App{Version: "test", Out: out, Err: errb, Store: session.Store{Dir: t.TempDir()}}
			_ = app.dispatch(context.Background(), args)
			text := out.String() + errb.String()
			for _, bad := range []string{"\n  -interval", "\n  -force", "\n  -all", "\n  -check"} {
				if strings.Contains(text, bad) {
					t.Errorf("%v: single-dash long flag in usage:\n%s", args, text)
				}
			}
		}
	}
	app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
	if err := app.dispatch(context.Background(), []string{"update", "--help"}); err != nil {
		t.Fatal(err)
	}
	if out := app.Out.(*bytes.Buffer).String(); !strings.Contains(out, "\n  -c, --check ") {
		t.Errorf("update --help: want -c and --check, got:\n%s", out)
	}
	app = &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
	err := app.dispatch(context.Background(), []string{"ssh", "--bogus"})
	var uerr usageError
	if !errors.As(err, &uerr) || !strings.Contains(uerr.msg, "(see sortie ssh --help)") {
		t.Errorf("ssh --bogus: err = %v, want see-help usage error", err)
	}
	for _, args := range [][]string{{"rm", "--all", "x"}, {"rm", "--all", "bad!"}} {
		app = &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
		err = app.dispatch(context.Background(), args)
		if !errors.As(err, &uerr) || !strings.Contains(uerr.msg, "not both") {
			t.Errorf("%v: err = %v, want not-both usage error", args, err)
		}
	}
}

// Every command, flag and environment description, including wrapped lines,
// starts in the same column as its section's first one.
func TestHelpColumnsAlign(t *testing.T) {
	app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
	app.help()
	app.cmdHelp("run")
	for _, cmd := range []string{"wait", "rm", "update"} {
		if err := app.dispatch(context.Background(), []string{cmd, "--help"}); err != nil {
			t.Fatalf("%s --help: %v", cmd, err)
		}
	}
	want := map[string]int{}
	section := ""
	check := func(col int, line string) {
		if first, ok := want[section]; !ok {
			want[section] = col
		} else if col != first {
			t.Errorf("%s description at column %d, want %d: %q", section, col, first, line)
		}
	}
	for line := range strings.SplitSeq(app.Out.(*bytes.Buffer).String(), "\n") {
		indent := len(line) - len(strings.TrimLeft(line, " "))
		switch {
		case strings.HasPrefix(line, "  sortie "):
			section = "usage"
		case strings.HasPrefix(line, "  -"):
			section = "flags"
		case indent == 2 && line[2] >= 'A' && line[2] <= 'Z':
			section = "env"
		case indent > 2 && section != "":
			check(indent, line) // a wrapped description
			continue
		default:
			section = ""
			continue
		}
		gap := strings.Index(line[2:], "  ")
		if gap < 0 {
			continue // the name alone; its description is on the next line
		}
		check(2+gap+len(line[2+gap:])-len(strings.TrimLeft(line[2+gap:], " ")), line)
	}
	if len(want) != 3 {
		t.Fatalf("found sections %v, want usage, flags and env", want)
	}
}

// Nothing launches without run, and run forwards only what follows PROFILE: a mistyped command, flag
// or profile fails before a machine starts instead of reaching the profile.
func TestLaunchNeedsRun(t *testing.T) {
	for _, args := range [][]string{{"--rm", "20261207-132529"}, {"-r", "doc"}, {"review"}, {"deploy"}} {
		app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
		var ue usageError
		if err := app.dispatch(context.Background(), args); !errors.As(err, &ue) {
			t.Errorf("dispatch %q: got %v, want a usage error", args, err)
		}
	}
	for _, args := range [][]string{{"--revm-message=install foo"}, {"-r", "doc"}, {"--push"}, {"review", "--", "x"}} {
		var ue usageError
		if _, err := parseRunFlags(args); !errors.As(err, &ue) {
			t.Errorf("run %q: got %v, want a usage error", args, err)
		}
	}
	f, err := parseRunFlags([]string{"--detach", "gauntlet", "-r", "doc", "--keep"})
	if err != nil || !f.detach || f.keep || strings.Join(f.gauntlet, " ") != "-r doc --keep" {
		t.Errorf("--detach gauntlet -r doc --keep: %+v, %v", f, err)
	}
}

// Every help spelling the FlagSet commands treat as ErrHelp (-h, --h,
// -help, --help, each with an optional "=value" the flag package
// discards) shows help on stdout with exit 0 on every command, top-level
// included, except top-level "=value" forms: a usage error (exit 2),
// never a forwarded launch flag. Near-misses (--he, --helpfoo) are never
// help.
func TestHelpSpellingsUniform(t *testing.T) {
	for _, tok := range []string{"-h", "--h", "-help", "--help", "-h=x", "--h=x", "-help=x", "--help=x"} {
		for _, cmd := range []string{"attach", "logs", "status", "pull", "ssh", "ls", "list", "doctor", "version", "wait", "rm", "update", "run"} {
			app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
			if err := app.dispatch(context.Background(), []string{cmd, tok}); err != nil {
				t.Errorf("%s %s: err = %v, want help (nil)", cmd, tok, err)
			}
			want := "Usage: sortie " + cmd
			if !strings.Contains(app.Out.(*bytes.Buffer).String(), want) {
				t.Errorf("%s %s: want usage on stdout, got %q (stderr %q)", cmd, tok, app.Out.(*bytes.Buffer).String(), app.Err.(*bytes.Buffer).String())
			}
			if app.Err.(*bytes.Buffer).Len() != 0 {
				t.Errorf("%s %s: stderr not empty: %q", cmd, tok, app.Err.(*bytes.Buffer).String())
			}
		}
	}
	for _, tok := range []string{"-h", "--h", "-help", "--help"} {
		app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
		if err := app.dispatch(context.Background(), []string{tok}); err != nil {
			t.Errorf("%s: err = %v, want help (nil)", tok, err)
		}
		if app.Out.(*bytes.Buffer).Len() == 0 || app.Err.(*bytes.Buffer).Len() != 0 {
			t.Errorf("%s: want help on stdout only", tok)
		}
		app = &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
		if err := app.dispatch(context.Background(), []string{tok, "ls"}); err != nil {
			t.Errorf("%s ls: err = %v, want ls help (nil)", tok, err)
		}
		if !strings.Contains(app.Out.(*bytes.Buffer).String(), "Usage: sortie ls") {
			t.Errorf("%s ls: want ls usage on stdout, got %q", tok, app.Out.(*bytes.Buffer).String())
		}
	}
	for _, args := range [][]string{{"--help=x"}, {"--h=x"}, {"-help=x"}, {"-h=x"}, {"--help=x", "ls"}, {"--version=x"}, {"-version=x"}, {"--version="}} {
		app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
		err := app.dispatch(context.Background(), args)
		var ue usageError
		if !errors.As(err, &ue) || !strings.Contains(ue.msg, "takes no value") {
			t.Errorf("%v: err = %v, want usage error takes-no-value", args, err)
		}
		if app.Out.(*bytes.Buffer).Len() != 0 {
			t.Errorf("%v: stdout not empty", args)
		}
	}
	for _, args := range [][]string{{"ls", "--he"}, {"ls", "--helpfoo"}} {
		app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
		err := app.dispatch(context.Background(), args)
		if _, ok := errors.AsType[usageError](err); !ok {
			t.Errorf("%v: err = %v, want usageError", args, err)
		}
	}
	app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
	if err := app.dispatch(context.Background(), []string{"status", "--h=x=y"}); err != nil {
		t.Errorf("status --h=x=y: err = %v, want help (nil)", err)
	}
	// `--help CMD extra` reaches the help case, so its usage error names
	// help, not "--help". A doctor gauntlet-flag operand gets the same
	// see-help pointer as a bad flag elsewhere.
	for _, args := range [][]string{{"--help", "ls", "extra"}, {"help", "x", "y"}} {
		app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
		err := app.dispatch(context.Background(), args)
		var ue usageError
		if !errors.As(err, &ue) || ue.msg != "help expects at most one command" {
			t.Errorf("%v: err = %v, want help expects-at-most-one usage error", args, err)
		}
	}
	app = &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
	err := app.dispatch(context.Background(), []string{"doctor", "--bogus"})
	var ue usageError
	if !errors.As(err, &ue) || !strings.Contains(ue.msg, "(see sortie doctor --help)") {
		t.Errorf("doctor --bogus: err = %v, want see-help usage error", err)
	}
	if app.Out.(*bytes.Buffer).Len() != 0 {
		t.Errorf("doctor --bogus: stdout not empty (checks ran)")
	}
}

// doctor starts nothing, so it refuses the launch-only --message like
// --detach/--keep, not accept it silently.
func TestDoctorRejectsMessage(t *testing.T) {
	app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
	err := app.dispatch(context.Background(), []string{"doctor", "--message=install foo"})
	var ue usageError
	if !errors.As(err, &ue) || !strings.Contains(ue.msg, "unknown flag --message (see sortie doctor --help)") {
		t.Errorf("doctor --message: err = %v, want usage error naming the flag", err)
	}
	if app.Out.(*bytes.Buffer).Len() != 0 {
		t.Errorf("doctor --message: stdout not empty (checks ran)")
	}
}
