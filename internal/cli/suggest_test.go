package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// A mistyped command names the command meant; the token itself is never echoed.
func TestUnknownCommandSuggestion(t *testing.T) {
	cases := map[string]string{
		"stauts":  "status",
		"lst":     "ls",
		"prun":    "prune",
		"docotor": "doctor",
		"hepl":    "help",
		"lista":   "list",
	}
	for typo, want := range cases {
		app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
		err := app.dispatch(context.Background(), []string{typo})
		var uerr usageError
		if !errors.As(err, &uerr) {
			t.Fatalf("%s: err = %v (%T), want usageError", typo, err, err)
		}
		// The token is not echoed, so the line is fixed: only the name varies.
		if want := `unknown command; did you mean "` + want + `"? (see sortie --help)`; uerr.msg != want {
			t.Errorf("%s: msg = %q, want %q", typo, uerr.msg, want)
		}
	}
	// Nothing close enough (and a flag token is not a command): the plain line, no guess.
	for _, args := range [][]string{{"zzzzzz"}, {"--bogus"}, {"q"}, {"help", "zzzzzz"}, {"schema", "zzzzzz"}} {
		app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
		err := app.dispatch(context.Background(), args)
		var uerr usageError
		if !errors.As(err, &uerr) {
			t.Fatalf("%q: err = %v (%T), want usageError", args, err, err)
		}
		if !strings.Contains(uerr.msg, "unknown command") || strings.Contains(uerr.msg, "did you mean") {
			t.Errorf("%q: msg = %q, want a plain unknown command", args, uerr.msg)
		}
	}
	// The schema subcommand suggests too, under its own prefix.
	app := &App{Version: "test", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
	err := app.dispatch(context.Background(), []string{"schema", "stauts"})
	var uerr usageError
	if !errors.As(err, &uerr) || !strings.Contains(uerr.msg, `schema: unknown command; did you mean "status"?`) {
		t.Errorf("schema stauts: err = %v, want the prefixed suggestion", err)
	}
}

// closestCommand picks the nearest name and gives up past two edits.
func TestClosestCommand(t *testing.T) {
	cases := []struct{ in, want string }{
		{"ls", "ls"},
		{"lst", "ls"},
		{"list", "list"},
		{"attatch", "attach"},
		{"a", ""},
		{"", ""},
		{"zzzzzz", ""},
		{"--bogus", ""},
	}
	for _, tc := range cases {
		if got := closest(tc.in, commandNames); got != tc.want {
			t.Errorf("closest(%q, commandNames) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// editDistance is Levenshtein, capped at limit+1.
func TestEditDistance(t *testing.T) {
	cases := []struct {
		a, b  string
		limit int
		want  int
	}{
		{"", "", 2, 0},
		{"abc", "abc", 2, 0},
		{"abc", "abd", 2, 1},
		{"abc", "ab", 2, 1},
		{"stauts", "status", 2, 2},
		{"abc", "xyz", 2, 3}, // abandoned as limit+1
		{"a", "abcdef", 2, 3},
		{"héllo", "hello", 2, 1}, // runes, not bytes
	}
	for _, tc := range cases {
		if got := editDistance(tc.a, tc.b, tc.limit); got != tc.want {
			t.Errorf("editDistance(%q, %q, %d) = %d, want %d", tc.a, tc.b, tc.limit, got, tc.want)
		}
	}
}
