package cli

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

// An explicit empty ID, such as a script's unset "$ID", never selects the default session.
func TestEmptyIDIsAUsageError(t *testing.T) {
	a, out, _ := emptyApp(t)
	const id = "1207-150000"
	if err := a.Store.SaveNew(&session.Session{ID: id, Name: "worker", Backend: "ssh", Profile: "bench", Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if s, err := a.resolve(t.Context(), ""); err != nil || s.ID != id {
		t.Fatalf("default session = %v, %v", s, err)
	}
	for _, line := range []string{
		"history", "events", "audit", "journal", "logs --saved", "logs", "snapshot", "health", "diagnose", "stop", "start",
		"restart", "resume", "git-login", "inspect", "top", "diff", "artifacts ls", "stats", "stats --no-stream", "rm", "rm --dry-run",
		"status", "attach", "pull", "wait", "keepalive",
	} {
		for _, args := range [][]string{append(strings.Fields(line), ""), append(strings.Fields(line), "--", "")} {
			out.Reset()
			err := a.dispatch(t.Context(), args)
			if _, code := errorKindOf(err); code != 2 || err.Error() != errEmptyID.Error()+" (see sortie "+strings.Fields(line)[0]+" --help)" || out.Len() != 0 {
				t.Errorf("%q = %v (exit %d), stdout %q", args, err, code, out)
			}
		}
	}
	if !a.Store.Exists(id) {
		t.Error("session removed")
	}
}

func TestActionCommandsNameUnknownFlags(t *testing.T) {
	a, _, _ := emptyApp(t)
	lines := map[string]string{
		"archive save --bogus": "unknown flag --bogus (see sortie archive --help)",
		"archive save x --yes": "--yes belongs to archive prune (see sortie archive --help)",
		"archive ls --bogus":   "unknown flag --bogus (see sortie archive --help)",
		"archive ls x":         "archive ls takes no arguments (see sortie archive --help)",
		"job run -f.hcl":       "unknown flag -f.hcl (see sortie job --help)",
		"job stop --bogus x":   "unknown flag --bogus (see sortie job --help)",
		"job wait x --bogus":   "unknown flag --bogus (see sortie job --help)",
		"job ls --bogus":       "unknown flag --bogus (see sortie job --help)",
		"recover --bogus":      "unknown flag --bogus (see sortie recover --help)",
		"recover --scn":        "unknown flag --scn; did you mean --scan? (see sortie recover --help)",
		"recover --scan x":     "recover needs --scan or ID (see sortie recover --help)",
		"recover":              "recover needs --scan or ID (see sortie recover --help)",
		"cache ls --bogus":     "unknown flag --bogus (see sortie cache --help)",
		"cache ls x":           "cache ls takes no arguments (see sortie cache --help)",
		"system df --bogus":    "unknown flag --bogus (see sortie system --help)",
		"system orphans x":     "system orphans takes no arguments (see sortie system --help)",
		"doctor --profle=x":    "unknown flag --profle; did you mean --profile? (see sortie doctor --help)",
		"doctor --profile":     "--profile needs a value (see sortie doctor --help)",
		"doctor bench":         "doctor takes no arguments; name a profile with --profile (see sortie doctor --help)",
	}
	if runtime.GOOS != "windows" {
		lines["job logs x --stdrr"] = "unknown flag --stdrr; did you mean --stderr? (see sortie job --help)"
		lines["job logs --task --stderr x"] = "--task needs a value (see sortie job --help)"
		lines["job logs --alloc= x"] = "--alloc needs a value (see sortie job --help)"
		lines["job logs --alloc 12 x"] = "--alloc needs a full allocation UUID (see sortie job --help)"
	}
	for line, want := range lines {
		if err := a.dispatch(t.Context(), strings.Fields(line)); !errors.As(err, new(usageError)) || err.Error() != want {
			t.Errorf("%s = %v, want %q", line, err, want)
		}
	}
}

func TestActionCommandsAcceptDoubleDash(t *testing.T) {
	a, _, _ := emptyApp(t)
	for _, line := range []string{"archive save -- first", "recover -- x"} {
		if err := a.dispatch(t.Context(), strings.Fields(line)); !errors.As(err, new(session.NotFoundError)) {
			t.Errorf("%s = %v, want not found", line, err)
		}
	}
	// Accepted arguments get as far as the missing Nomad server.
	want := a.dispatch(t.Context(), []string{"job", "ls"})
	if want == nil || errors.As(want, new(usageError)) {
		t.Fatalf("job ls = %v", want)
	}
	if err := os.WriteFile("-f.hcl", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"job ls --", "job run -- -f.hcl", "job stop -- render", "job wait -- render", "job logs -- render", "job logs -f -- render"} {
		if err := a.dispatch(t.Context(), strings.Fields(line)); err == nil || err.Error() != want.Error() {
			t.Errorf("%s = %v, want %v", line, err, want)
		}
	}
	for _, line := range []string{"archive ls --", "cache ls --", "system df --", "system orphans --"} {
		if err := a.dispatch(t.Context(), strings.Fields(line)); err != nil {
			t.Errorf("%s = %v", line, err)
		}
	}
}

func TestDoubleDashWithoutFlags(t *testing.T) {
	for line, want := range map[string]string{
		"completion -- zsh":             "compdef",
		"completion zsh --":             "compdef",
		"completion candidates -- :pru": "prune",
		"schema -- logs":                `"name":"logs"`,
	} {
		if out, _, err := tryCLI(t, line); err != nil || !strings.Contains(out, want) {
			t.Errorf("%s: %q, %v", line, out, err)
		}
	}
	for _, line := range []string{"sync -- worker a b", "cache-save -- worker"} {
		if _, _, err := tryCLI(t, line); !errors.As(err, new(session.NotFoundError)) {
			t.Errorf("%s = %v, want not found", line, err)
		}
	}
}
