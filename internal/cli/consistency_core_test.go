package cli

import (
	"bytes"
	"errors"
	"flag"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

// tryCLI dispatches one command line, split at spaces, on a fresh App with an empty store.
func tryCLI(t *testing.T, line string) (stdout, stderr string, err error) {
	t.Helper()
	var out, errb bytes.Buffer
	a := &App{Version: "test", Out: &out, Err: &errb, Store: session.Store{Dir: t.TempDir()}}
	err = a.dispatch(t.Context(), strings.Fields(line))
	return out.String(), errb.String(), err
}

func TestHelpAfterOtherArguments(t *testing.T) {
	for line, want := range map[string]string{
		"prune --dry-run --help":    "sortie prune",
		"prune x --help":            "sortie prune",
		"schema logs --help":        "sortie schema",
		"profiles x --help":         "sortie profiles",
		"version x --help":          "sortie version",
		"--version x --help":        "sortie version",
		"help logs --help":          "sortie logs",
		"help profile bench --help": "sortie run [OPTIONS] bench",
		"stop --bogus --help":       "sortie stop",
		"skill install x --help":    "sortie skill",
	} {
		if out, _, err := tryCLI(t, line); err != nil || !strings.Contains(out, "Usage: "+want) {
			t.Errorf("%s: %q, %v", line, out, err)
		}
	}
}

// A command that declares no flags names an unknown one instead of reading it as an operand.
func TestUnknownFlagIsNamed(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, c := range schemaCommands {
		if !takesNoFlags(c.Name) {
			continue
		}
		for _, line := range []string{c.Name + " --bogus", c.Name + " a --bogus=secret"} {
			want := "unknown flag --bogus (see sortie " + c.Name + " --help)"
			if out, _, err := tryCLI(t, line); !errors.As(err, new(usageError)) || err.Error() != want || out != "" {
				t.Errorf("%s = %v, want %q", line, err, want)
			}
		}
	}
	for line, want := range map[string]string{
		"stop ---x=secret":             "bad flag syntax (see sortie stop --help)",
		"stop --all":                   "unknown flag --all (see sortie stop --help)",
		"skill install --bogus":        "unknown flag --bogus (see sortie skill --help)",
		"prune --dry-rn":               "unknown flag --dry-rn; did you mean --dry-run? (see sortie prune --help)",
		"-V":                           "unknown flag before the command (see sortie --help)",
		"-x ls":                        "unknown flag before the command (see sortie --help)",
		"--bogus=secret":               "unknown flag before the command (see sortie --help)",
		"logs -Z5":                     "unknown flag -Z5 (see sortie logs --help)",
		"wait -bogus":                  "unknown flag -bogus (see sortie wait --help)",
		"logs --follow=x":              `--follow expects true or false (see sortie logs --help)`,
		"history --since 1w":           `--since expects a duration; use units such as 30m, 12h or 7d (see sortie history --help)`,
		"run --ttl 7x bench":           "--ttl needs a positive duration; use units such as 30m, 12h or 7d",
		"run --xy bench":               "unknown flag; options go before PROFILE (see sortie run --help)",
		"run --id=5 bench":             "unknown flag; options go before PROFILE (see sortie run --help)",
		"run --tty=yes bench":          "--tty expects true or false",
		"kill worker":                  "unknown command; use sortie stop (see sortie --help)",
		"status --":                    "no session",
		"archive prune --older-than 7": `--older-than expects a duration; use units such as 30m, 12h or 7d`,
	} {
		if _, _, err := tryCLI(t, line); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s = %v, want %q", line, err, want)
		}
	}
	if entries, err := os.ReadDir("."); err != nil || len(entries) != 0 {
		t.Errorf("files created: %v, %v", entries, err)
	}
}

// Commands whose operands are a command line, or that own flags, keep parsing them themselves.
func TestTakesNoFlags(t *testing.T) {
	for _, name := range []string{"run", "ssh", "exec", "batch", "compose", "job", "logs", "rm", "prune", "nosuch"} {
		if takesNoFlags(name) {
			t.Errorf("takesNoFlags(%s)", name)
		}
	}
	if out, _, err := tryCLI(t, "completion candidates -- :pru"); err != nil || !strings.Contains(out, "prune") {
		t.Errorf("completion candidates: %q, %v", out, err)
	}
}

func TestDoubleDashBeforeID(t *testing.T) {
	for _, line := range []string{"stop -- worker", "health -- worker", "status -- worker", "top -- worker", "artifacts ls -- worker", "journal -- worker"} {
		if _, _, err := tryCLI(t, line); !errors.As(err, new(session.NotFoundError)) {
			t.Errorf("%s = %v, want not found", line, err)
		}
	}
}

func TestRunCombinedShortFlags(t *testing.T) {
	for line, detach := range map[string]bool{
		"-dit bench": true, "-itd bench": true, "-d bench": true, "-ti bench": false, "--tty --interactive bench": false,
	} {
		f, err := parseRunFlags(strings.Fields(line))
		if err != nil || f.detach != detach || f.profile != "bench" {
			t.Errorf("%s: detach %t, profile %q, %v", line, f.detach, f.profile, err)
		}
	}
	for _, line := range []string{"-dx bench", "-dtx bench"} {
		if _, err := parseRunFlags(strings.Fields(line)); !errors.As(err, new(usageError)) {
			t.Errorf("%s = %v, want a usage error", line, err)
		}
	}
}

func TestAttachedShortValues(t *testing.T) {
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	fs.Bool("f", false, "")
	fs.String("n", "", "")
	for line, want := range map[string][]string{
		"-n3 worker":  {"-n", "3", "worker"},
		"-fn3 worker": {"-f", "-n", "3", "worker"},
		"-fn 3 -f":    {"-f", "-n", "3", "-f"},
		"-fn=3 -f":    {"-f", "-n", "3", "-f"},
		"-na=b -f":    {"-n", "a=b", "-f"},
		"-n=3":        {"-n=3"},
		"-fx3":        {"-fx3"},
	} {
		if got := splitShortFlags(fs, strings.Fields(line)); !slices.Equal(got, want) {
			t.Errorf("%s -> %q, want %q", line, got, want)
		}
	}
}

func TestFlagErrorKeepsTypedDashes(t *testing.T) {
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Duration("wait", time.Second, "")
	fs.String("n", "", "")
	for line, want := range map[string]string{
		"-wait 1d": `-wait expects a duration; use units such as 30m, 12h or 7d`,
		"--n":      "--n needs a value",
		"-n":       "-n needs a value",
	} {
		args := strings.Fields(line)
		if got := flagErrorText(fs, args, fs.Parse(args)); got != want {
			t.Errorf("%s: %q, want %q", line, got, want)
		}
	}
}

func TestDestructiveSuggestionsNeedOneEdit(t *testing.T) {
	for in, want := range map[string]string{"prun": "prune", "prnue": "prune", "rmm": "rm", "rm": "rm", "prn": "", "xrmx": ""} {
		if got := closest(in, []string{"prune", "rm"}); got != want {
			t.Errorf("closest(%s) = %q, want %q", in, got, want)
		}
	}
}

// The numeric ID helps only when the name is gone.
func TestLocalIDHint(t *testing.T) {
	const hint = "after removal, use the numeric ID"
	if _, _, err := tryCLI(t, "journal gone"); err == nil || !strings.Contains(err.Error(), hint) {
		t.Errorf("journal gone = %v", err)
	}
	if _, _, err := tryCLI(t, "journal bad!"); !errors.As(err, new(usageError)) || strings.Contains(err.Error(), hint) {
		t.Errorf("journal bad! = %v", err)
	}
}

func TestHelpNamesDefaultSessionAndActions(t *testing.T) {
	for _, name := range commandNames {
		out, _, err := tryCLI(t, name+" --help")
		if err != nil || name != "help" && strings.Count(out, "  -h, --help ") != 1 {
			t.Errorf("%s --help lacks one -h, --help line: %v\n%s", name, err, out)
		}
	}
	for _, name := range []string{"start", "stop", "restart", "resume", "attach", "health", "artifacts"} {
		if out, _, _ := tryCLI(t, name+" --help"); !strings.Contains(strings.Join(strings.Fields(out), " "), idDefaultHelp) {
			t.Errorf("%s --help does not say which session is the default:\n%s", name, out)
		}
	}
	for line, want := range map[string]string{
		"stats --help":      "Press Ctrl-C to stop",
		"supervisor --help": "supervisor status|start|enable|disable",
		"artifacts --help":  "artifacts ls [ID] | artifacts pull ID DEST",
		"run --help":        "-i, --interactive, -t, --tty",
	} {
		if out, _, _ := tryCLI(t, line); !strings.Contains(out, want) {
			t.Errorf("%s lacks %q:\n%s", line, want, out)
		}
	}
}

func TestEmptyListingsGoToStderr(t *testing.T) {
	for line, want := range map[string]string{
		"stats --all":       "no sessions\n",
		"supervisor status": "no monitored workloads\n",
	} {
		if out, errOut, err := tryCLI(t, line); err != nil || out != "" || errOut != want {
			t.Errorf("%s: stdout %q, stderr %q, %v", line, out, errOut, err)
		}
	}
}
