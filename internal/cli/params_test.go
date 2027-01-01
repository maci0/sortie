package cli

import (
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func TestDaysInDurations(t *testing.T) {
	a, _, _ := fleetCLI(t, "services:\n  web:\n    backend: ssh\n    host: box\n    profile: bench\n    reconcile: true\n    timeout: 1d\n    ttl: 7d\n"+
		"    healthcheck: {command: x, interval: 1d, timeout: 1d12h}\npools:\n  web: {min: 0, idle_after: 2d}\n")
	for _, line := range []string{"history --since 1d", "events --follow=false --since 30d", "archive prune --older-than 7d"} {
		if err := a.dispatch(t.Context(), strings.Fields(line)); err != nil {
			t.Errorf("%s = %v", line, err)
		}
	}
	wantUsage(t, a, "keepalive --interval 1d", "at least one session")
	wantUsage(t, a, "wait --timeout 1d --interval 1d a b", "at most one session")
	wantUsage(t, a, "reconcile --interval 1d --watch", "--watch needs --yes")
	wantUsage(t, a, "compose watch --interval 1d nope . sub", "unknown Compose service")
	cfg, err := readCompose("sortie.yaml")
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := cfg.jobs(newFleetState())
	if err != nil {
		t.Fatal(err)
	}
	const day = 24 * time.Hour
	f := jobs[0].run
	if f.timeout != day || f.ttl != 7*day || time.Duration(f.check.Interval) != day || time.Duration(f.check.Timeout) != 36*time.Hour || time.Duration(cfg.Pools["web"].IdleAfter) != 2*day {
		t.Errorf("manifest durations: timeout %v, ttl %v, check %+v, pool %+v", f.timeout, f.ttl, f.check, cfg.Pools["web"])
	}
	t.Setenv("SORTIE_NOMAD_IDLE", "1d")
	if d, err := nomadIdle(); err != nil || d != day {
		t.Errorf("SORTIE_NOMAD_IDLE=1d: %v, %v", d, err)
	}
	t.Setenv("SORTIE_NOMAD_IDLE", "1w")
	if _, err := nomadIdle(); err == nil || !strings.Contains(err.Error(), durationUnits) {
		t.Errorf("SORTIE_NOMAD_IDLE=1w: %v", err)
	}
	out, _, err := tryCLI(t, "wait --help")
	if err != nil || !strings.Contains(out, "--interval=DUR") || !strings.Contains(out, "(default 1m)") || !strings.Contains(out, "--timeout=DUR") {
		t.Errorf("wait --help: %v\n%s", err, out)
	}
}

// One wrong parameter gets one message, followed by the command's help.
func TestParameterMessages(t *testing.T) {
	a, _, _ := fleetCLI(t, previewManifest)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	actions, compose := orList(batchActions), orList(composeActions)
	for line, want := range map[string]string{
		"logs --follow=x":                       "--follow expects true or false",
		"batch --parallel x":                    "--parallel expects a whole number",
		"budget --daily-hours x":                "--daily-hours expects a number",
		"batch --parallel 99999999999999999999": `invalid value "99999999999999999999" for --parallel: value out of range`,

		"batch":                               "batch needs --label KEY=VALUE and an action: " + actions,
		"batch --label a=1":                   "batch needs an action: " + actions,
		"batch --parallel 99":                 "--parallel expects 1-32",
		"batch --label a=1 stop --parallel 0": "--parallel expects 1-32",
		"batch --label a=1 bogus":             "unknown batch action; use " + actions,
		"batch stop":                          "batch needs --label KEY=VALUE",
		"batch --label bad stop":              "--label expects KEY=VALUE",
		"batch --label a=1 exec":              "batch exec needs a command",
		"batch --label a=1 stop x":            "batch stop takes no arguments; only exec takes a command",

		"compose":                        "compose needs an action: " + compose,
		"compose bogus":                  "unknown Compose action; use " + compose,
		"compose --parallel 0 ps":        "--parallel expects 1-32",
		"compose --parallel 0":           "--parallel expects 1-32",
		"compose ps x":                   "compose ps takes no arguments",
		"history --since -5m":            "--since expects a nonnegative duration",
		"events --since -5m":             "--since expects a nonnegative duration",
		"history a b":                    "history takes at most one ID or name",
		"budget x":                       "budget takes no arguments",
		"budget --daily-hours -1":        "--daily-hours expects a finite nonnegative number",
		"budget --daily-hours NaN":       "--daily-hours expects a finite nonnegative number",
		"budget --max-active -1":         "--max-active expects a nonnegative whole number",
		"reconcile --parallel 33":        "--parallel expects 1-32",
		"reconcile --interval 0s":        "--interval expects a positive duration",
		"reconcile --watch":              "--watch needs --yes",
		"reconcile --watch -y --dry-run": "--watch cannot be combined with --dry-run",
		"reconcile x":                    "reconcile takes no arguments; name the manifest with --file",
		"keepalive":                      "keepalive needs at least one session ID or name",
		"keepalive --interval -1s a":     "--interval expects a positive duration",
		"rename a":                       "rename needs ID NAME",
		"rename a 9x":                    "invalid NAME (" + nameRules + ")",
		"wait --timeout -5s":             "--timeout expects a nonnegative duration",
		"wait --interval 0s":             "--interval expects a positive duration",

		"compose init --file new.yaml --service 9x":  "invalid --service (" + nameRules + ")",
		"compose init --file new.yaml --backend=ssh": "--backend=ssh needs --host",
		"compose init --file new.yaml --profile=":    "--profile needs a value",
		"compose watch 9x . sub":                     "invalid SERVICE (" + nameRules + ")",
		"compose watch --interval 0s web . sub":      "--interval expects a positive duration",
		"compose --template 9x ps":                   "invalid --template (" + nameRules + ")",
		"compose template save 9x":                   "invalid template NAME (" + nameRules + ")",

		"ls --sort foo":           "--sort expects created, name, backend or profile",
		"ls --filter foo=bar":     `invalid value "foo=bar" for --filter: unknown filter; use backend, name, profile, label or status`,
		"ls --filter status=nope": `invalid value "status=nope" for --filter: unknown status; use running, stopped, refused, finished, failed or unknown`,

		"nomad":                                  "expected nomad start, status, logs or stop",
		"compose rolling-update nosuch":          "unknown Compose service",
		"compose watch web .":                    "watch expects SERVICE LOCAL REMOTE",
		"compose scale nosuch=1":                 "unknown Compose service",
		"compose scale web=x":                    "scale expects SERVICE=N with a whole number N",
		"compose scale web=":                     "scale expects SERVICE=N with a whole number N",
		"compose scale web=257":                  "web: scale expects N within 0-256",
		"compose scale web=-1":                   "web: scale expects N within 0-256",
		"compose scale web=99999999999999999999": "web: scale expects N within 0-256",
		"ls --format=":                           "--format needs a value",
		"inspect --format= x":                    "--format needs a value",
		"inspect -f= x":                          "-f needs a value",
		"node drain 9bad":                        "node drain needs a full Nomad node UUID",
		"node stats x":                           "node stats needs a full Nomad node UUID",

		"nomad x":    "expected nomad start, status, logs or stop",
		"cache":      "expected cache ls or prune",
		"system x":   "expected system df, orphans, prune or prune-boot",
		"supervisor": "expected supervisor status, start, enable or disable",
		"service x":  "expected service install, uninstall, status or run",
		"node x":     "expected node ls, drain or stats",
		"job x":      "expected job run, ls, logs, wait or stop",
		"archive x":  "expected archive save, ls or prune",
		"info x":     "info takes no arguments",
		"ps x":       "ps takes no arguments; select one with --filter name=NAME",
	} {
		err := a.dispatch(t.Context(), strings.Fields(line))
		words := strings.Fields(line)
		command := words[0]
		if len(words) > 1 && command == "compose" && slices.Contains([]string{"init", "watch", "rolling-update", "template"}, words[1]) {
			command += " " + words[1]
		}
		want = hintError{errors.New(want), "(see sortie " + command + " --help)"}.Error()
		if !errors.As(err, new(usageError)) || err.Error() != want {
			t.Errorf("%s = %v, want %q", line, err, want)
		}
	}
	for manifest, want := range map[string]string{
		"services:\n  9x: {profile: bench}\n":                                                                            "invalid service name (" + nameRules,
		"services:\n  web: {profile: bench, timeout: -5m}\n":                                                             "web: timeout expects a nonnegative duration",
		"services:\n  web: {profile: bench, replicas: 257}\n":                                                            "web: replicas expects 0-256",
		"services:\n  a: {backend: ssh, host: b, profile: bench, replicas: 200}\n  b: {profile: bench, replicas: 200}\n": "more than 256 replicas in total",
	} {
		if err := os.WriteFile("sortie.yaml", []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
		wantUsage(t, a, "compose config", want)
	}
	if _, err := os.Stat("new.yaml"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused init wrote a manifest: %v", err)
	}
}

func TestMisplacedOptions(t *testing.T) {
	a, _, _ := fleetCLI(t, previewManifest)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	for line, want := range map[string]string{
		"cache ls --yes":                               "--yes belongs to cache prune (see sortie cache --help)",
		"cache ls -y":                                  "-y belongs to cache prune (see",
		"cache --yes prune":                            "--yes belongs to cache prune; put it after prune (see",
		"cache --bogus prune":                          "unknown flag --bogus (see",
		"system df --dry-run":                          "--dry-run belongs to system prune or prune-boot (see",
		"system --yes prune-boot":                      "put it after prune-boot (see",
		"archive ls --yes":                             "--yes belongs to archive prune (see",
		"archive save x --older-than 7d":               "--older-than belongs to archive prune (see",
		"job ls --follow":                              "--follow belongs to job logs (see",
		"job -f logs x":                                "-f belongs to job logs; put it after logs (see",
		"compose --profile x ps":                       "--profile belongs to compose init (see",
		"compose --profile x init":                     "--profile belongs to compose init; put it after init (see",
		"compose --interval 5s watch web . sub":        "--interval belongs to compose watch; put it after watch (see",
		"compose ps --once":                            "--once belongs to compose watch (see",
		"compose watch --non-interactive web . x":      "--non-interactive belongs to compose init (see",
		"compose ps -d":                                "-d belongs to compose up (see",
		"compose --detach ps":                          "--detach belongs to compose up (see",
		"compose --follow ps":                          "--follow belongs to compose events (see",
		"compose --follow=false ps":                    "--follow belongs to compose events (see",
		"compose -y ps":                                "-y does not apply to compose ps (see",
		"compose --dry-run events":                     "--dry-run does not apply to compose events (see",
		"compose --parallel 2 config":                  "--parallel does not apply to compose config (see",
		"compose template ls -f sortie.yaml":           "-f belongs to compose template save (see",
		"compose template ls --dry-run":                "--dry-run belongs to compose template save (see",
		"batch -l a=1 --yes stop":                      "--yes belongs to batch rm (see",
		"reconcile --interval 5s":                      "--interval requires --watch (see",
		"compose watch --once --interval 5s web . sub": "--interval cannot be combined with --once (see",
		"compose -y init":                              "-y does not apply to compose init (see",
		"compose --dry-run watch web . sub":            "--dry-run does not apply to compose watch (see",
		"compose rolling-update --parallel 2 web":      "--parallel does not apply to compose rolling-update (see",
		"config view --yes":                            "unknown flag --yes (see",
		"artifacts ls --yes":                           "unknown flag --yes (see",
	} {
		wantUsage(t, a, line, want)
	}
}

func TestHelpHint(t *testing.T) {
	// These name a command to run, or are refused by run, which words its own errors.
	for line, want := range map[string]string{
		"inspect --format json x":        "--format takes a Go template; for JSON use sortie -o json inspect",
		"compose logs -f":                "compose logs prints a snapshot; follow one session with sortie logs -f NAME",
		"run --image x --pull bad bench": "--pull expects always, missing or never",
		"ls -o json":                     "-o is a global flag; put it before the command (sortie -o json ls)",
		"help a b":                       "help expects at most one command (see sortie --help)",
	} {
		if _, _, err := tryCLI(t, line); err == nil || err.Error() != want {
			t.Errorf("%s = %v, want %q", line, err, want)
		}
	}
	joined := errors.Join(usageErrf("a"), usageErrf("b"))
	if got := withHelpHint("rm", joined); got != joined {
		t.Errorf("joined errors became %v", got)
	}
	plain := errors.New("x")
	if got := withHelpHint("rm", plain); got != plain {
		t.Errorf("a failure became %v", got)
	}
	_, errOut, code := runJSON(t, session.Store{Dir: t.TempDir()}, "-ojson", "info", "x")
	if code != 2 || !strings.Contains(errOut, `"message":"info takes no arguments (see sortie info --help)"`) {
		t.Errorf("envelope %q, exit %d", errOut, code)
	}
}

func TestShortOptions(t *testing.T) {
	a, out, stderr := fleetCLI(t, previewManifest)
	if err := a.Store.Save(&session.Session{ID: "1207-150000", Backend: "ssh", Transport: session.TransportSSH, Addr: "box:22", User: "u", Profile: "bench", Labels: []string{"a=1"}}); err != nil {
		t.Fatal(err)
	}
	for line, want := range map[string]string{
		"batch -l a=1 --dry-run stop":   "1207-150000  would stop\n",
		"batch -la=1 --dry-run stop":    "1207-150000  would stop\n",
		"compose up --detach --dry-run": "web  would run ssh bench\n",
		"compose -d --dry-run up":       "web  would run ssh bench\n",
		"compose --yes --dry-run down":  "",
		"batch -l a=1 -y --dry-run rm":  "1207-150000  would rm\n",
	} {
		out.Reset()
		if err := a.dispatch(t.Context(), strings.Fields(line)); err != nil || out.String() != want {
			t.Errorf("%s: %q, %v, want %q", line, out, err, want)
		}
	}
	wantUsage(t, a, "doctor -a extra", "doctor takes no arguments")
	for _, line := range []string{"prune", "prune --dry-run", "prune --yes", "prune -y", "prune --yes --dry-run", "prune --yes=false", "prune -y=false"} {
		stderr.Reset()
		out.Reset()
		err := a.dispatch(t.Context(), append([]string{"-o", "json"}, strings.Fields(line)...))
		wantPreview := line == "prune" || strings.Contains(line, "--dry-run") || strings.Contains(line, "=false")
		if preview := strings.Contains(out.String(), "dry_run"); err != nil || preview != wantPreview {
			t.Errorf("%s: %q, %v (wantPreview=%t)", line, out, err, wantPreview)
		}
	}
	a.json = false
	wantUsage(t, a, "prune --dry-run=false", "use --yes to apply")
	wantUsage(t, a, "prune --yes=false --dry-run=false", "use --yes to apply")
	wantUsage(t, a, "node drain x", "use sortie drain ID for a session ID or name")
	wantUsage(t, a, "run --profile=shell", "unknown flag --profile; pass PROFILE as a positional argument")
	wantUsage(t, a, "doctor --profile=--help", "unknown --profile")
	wantUsage(t, a, "doctor --profile=/nonexistent", "unknown --profile")
	wantUsage(t, a, "doctor --all --host=", "--host needs a value")
	wantUsage(t, a, "run -w /tmp -o json bench", "-o is a global flag")
	wantUsage(t, a, "batch -l exec -o json stop", "-o is a global flag")
	if err := a.dispatch(t.Context(), []string{"inspect", "--format", "-h", "nosuch"}); !errors.As(err, new(session.NotFoundError)) {
		t.Errorf("inspect --format -h nosuch = %v, want NotFoundError (not help)", err)
	}
	wantUsage(t, a, "history --since -h", "--since expects a duration")
	wantUsage(t, a, "logs --saved -f nosuch", "--saved cannot follow a file")
	wantUsage(t, a, "batch -l a=1 exec -la=1 uptime", "put batch options before exec")
	wantUsage(t, a, "batch -l a=1 -- stop --dry-run", "batch stop takes no arguments")
	wantUsage(t, a, "compose -- ps --dry-run", "compose ps takes no arguments")
	wantUsage(t, a, "compose logs -- -f", "compose logs takes no arguments")
	wantUsage(t, a, "lock shell", "shell has no script")
	wantUsage(t, a, "lock bnch", `did you mean "bench"`)
	wantUsage(t, a, "budget --daily-hours=-0", "--daily-hours expects a finite nonnegative number")
	wantUsage(t, a, "nomad start extra", "nomad start takes no arguments")
	wantUsage(t, a, "supervisor status extra", "supervisor status takes no arguments")
	wantUsage(t, a, "context ls extra", "context ls takes no arguments")
	wantUsage(t, a, "skill install a b", "skill install takes at most one DIRECTORY")
	wantUsage(t, a, "-o json manager", "manager requires text output")
	a.json = false
	// history --since 0s filters out past events rather than returning all history.
	past := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	a.Now = func() time.Time { return past }
	a.record(&session.Session{ID: "1207-150000", Backend: "ssh", Profile: "bench"}, "started", nil)
	a.Now = func() time.Time { return past.Add(time.Hour) }
	out.Reset()
	if err := a.dispatch(t.Context(), []string{"history", "--since", "0s"}); err != nil || out.Len() != 0 {
		t.Errorf("history --since 0s: %q, %v (want empty)", out, err)
	}
	// Unknown context exits 1 (not_found), not 2 (usage).
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := a.dispatch(t.Context(), []string{"context", "show", "missing"}); err == nil {
		t.Error("context show missing succeeded")
	} else if kind, code := errorKindOf(err); kind != kindNotFound || code != 1 {
		t.Errorf("context show missing: kind=%s code=%d (%v), want not_found/1", kind, code, err)
	}
	// port with one LOCAL:REMOTE argument selects the default session.
	if err := a.dispatch(t.Context(), []string{"port", "not-a-port"}); !errors.As(err, new(usageError)) {
		t.Errorf("port not-a-port = %v, want usageError", err)
	}
	if err := (&App{Out: out, Err: stderr, Store: session.Store{Dir: t.TempDir()}}).dispatch(t.Context(), []string{"port", "8080:80"}); !errors.As(err, new(session.NotFoundError)) {
		t.Errorf("port 8080:80 on empty store = %v, want NotFoundError", err)
	}
}

// batch's command keeps its own -o.
func TestBatchCommandOutputOption(t *testing.T) {
	a, _, stderr := fleetCLI(t, "")
	for _, line := range []string{"batch -l a=1 exec kubectl get nodes -ojson", "batch -l a=1 exec kubectl get nodes -o json", "batch -l a=1 exec -- x --output=json"} {
		stderr.Reset()
		if err := a.dispatch(t.Context(), strings.Fields(line)); err != nil || stderr.String() != "no matching sessions\n" {
			t.Errorf("%s: %q, %v", line, stderr, err)
		}
	}
	for _, line := range []string{"batch -o json -l a=1 exec x", "batch -l a=1 stop -ojson"} {
		wantUsage(t, a, line, "is a global flag")
	}
}

// A help token after "--" is an operand, so only the error is printed.
func TestHelpTokenAsOperand(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	for _, c := range schemaCommands {
		if !slices.ContainsFunc(c.Args, func(arg schemaArg) bool { return arg.Name == "ACTION" }) {
			continue
		}
		out, _, err := tryCLI(t, c.Name+" -- --help")
		if !errors.As(err, new(usageError)) || out != "" {
			t.Errorf("%s -- --help: %q, %v", c.Name, out, err)
		}
	}
}

func TestComposeDetachFalse(t *testing.T) {
	a, _, _ := fleetCLI(t, previewManifest)
	for _, line := range []string{"compose up --detach=false", "compose -d=false --dry-run up", "compose up -d --detach=false"} {
		wantUsage(t, a, line, "compose up always detaches; follow a service with sortie logs -f NAME")
	}
}

func TestScalePoolBounds(t *testing.T) {
	a, out, _ := fleetCLI(t, previewManifest+"pools:\n  web: {min: 1, max: 3}\n")
	wantUsage(t, a, "compose scale web=4", "web: scale expects N within 1-3")
	wantUsage(t, a, "compose scale web=0", "web: scale expects N within 1-3")
	if err := a.dispatch(t.Context(), strings.Fields("compose --dry-run scale web=3")); err != nil || !strings.Contains(out.String(), "desired replicas: 3") {
		t.Errorf("scale web=3: %q, %v", out, err)
	}
}

// A failure that local state causes exits 1 without a pointer to the help.
func TestStateErrorsAreNotUsageErrors(t *testing.T) {
	a, _, _ := fleetCLI(t, previewManifest)
	if err := a.Store.SaveNew(&session.Session{ID: "1207-150000", Name: "worker", Backend: "ssh", Profile: "bench"}); err != nil {
		t.Fatal(err)
	}
	if err := a.dispatch(t.Context(), strings.Fields("compose template save saved")); err != nil {
		t.Fatal(err)
	}
	const missing = "no saved template with that name; list them with sortie compose template ls"
	for line, want := range map[string]string{
		"compose watch web . sub":                      "no active sessions for Compose service web",
		"compose template save saved":                  "template name already exists",
		"keepalive worker":                             "session 1207-150000 does not support keepalive",
		"compose --template nosuch up":                 missing,
		"compose watch --template nosuch web . sub":    missing,
		"compose rolling-update --template nosuch web": missing,
		"reconcile --template nosuch":                  missing,
	} {
		err := a.dispatch(t.Context(), strings.Fields(line))
		if _, code := errorKindOf(err); err == nil || code != 1 || err.Error() != want {
			t.Errorf("%s = %v (exit %d), want %q", line, err, code, want)
		}
	}
}

func TestCompletionAfterReplacingOption(t *testing.T) {
	a, _, _ := fleetCLI(t, "")
	if err := a.Store.SaveNew(&session.Session{ID: "1207-150000", Name: "worker", Backend: "ssh", Profile: "bench"}); err != nil {
		t.Fatal(err)
	}
	for words, offered := range map[string]bool{
		"rm": true, "rm --all": false, "rm --all=false": true, "rm --force": true,
		"stats": true, "stats --all": false, "stats -a": false, "recover": true, "recover --scan": false,
		"config": true, "config -f x.yaml": false, "config --file=x.yaml": false,
		"run -label a=b": true, "run -ttl 2h": true,
	} {
		if got, err := a.completionCandidates("", strings.Fields(words)); err != nil || (len(got) > 0) != offered {
			t.Errorf("%s: %q, %v", words, got, err)
		}
	}
}

func TestAttachedOutput(t *testing.T) {
	for line, json := range map[string]bool{"-ojson version": true, "-otext version": false, "-oauto version": false, "-ojson -otext version": false} {
		if out, _, err := tryCLI(t, line); err != nil || strings.HasPrefix(out, "{") != json {
			t.Errorf("%s: %q, %v", line, out, err)
		}
	}
	for line, want := range map[string]string{
		"-osecret version": "unknown flag before the command (see sortie --help)",
		"version -ojson":   "-ojson is a global flag; put it before the command (sortie -o json version)",
	} {
		if _, _, err := tryCLI(t, line); !errors.As(err, new(usageError)) || err.Error() != want {
			t.Errorf("%s = %v, want %q", line, err, want)
		}
	}
	if out, _, err := tryCLI(t, "completion candidates -- :pru -ojson"); err != nil || out != "prune\n" {
		t.Errorf("completion after -ojson: %q, %v", out, err)
	}
}

// bareValue matches an option whose value has no name; KEY=VALUE is one.
var bareValue = regexp.MustCompile(`--[a-z-]+=VALUE(  |\n)`)

func TestGeneratedHelp(t *testing.T) {
	for name := range extraHandlers {
		help := cmdUsage[name]
		if bare := bareValue.FindString(help); bare != "" {
			t.Errorf("%s --help has a bare placeholder: %s", name, bare)
		}
		for line := range strings.SplitSeq(help, "\n") {
			if len(line) > 100 && !strings.HasPrefix(line, "Usage: ") {
				t.Errorf("%s --help line has %d columns: %s", name, len(line), line)
			}
			if strings.Count(line, "default ") > 1 {
				t.Errorf("%s --help repeats a default: %s", name, line)
			}
		}
	}
	for name, wants := range map[string][]string{
		"inspect":   {"-f, --format=TEMPLATE\n"},
		"budget":    {"--daily-hours=HOURS "},
		"batch":     {"-l, --label=KEY=VALUE\n", "--parallel=N         concurrent workers, 1-32 (default 4)"},
		"compose":   {"--template=NAME", "--service=NAME", "--backend=NAME", "--profile=NAME", "--host=[USER@]HOST[:PORT]\n", "(default sortie.yaml)", "(default 2s)", "-d, --detach "},
		"job":       {"--alloc=UUID", "--task=NAME"},
		"keepalive": {"(default 10m)"},
		"reconcile": {"(default 1m)", "(default sortie.yaml)"},
		"events":    {"(default true)"},
		"ls":        {"--filter=KEY=VALUE\n"},
	} {
		for _, want := range wants {
			if !strings.Contains(cmdUsage[name], want) {
				t.Errorf("%s --help lacks %q:\n%s", name, want, cmdUsage[name])
			}
		}
	}
	for _, action := range []string{"init", "watch", "rolling-update", "template"} {
		if out, _, err := tryCLI(t, "compose "+action+" --help"); err != nil || strings.Contains(out, "=STRING") || strings.Contains(out, "=VALUE") {
			t.Errorf("compose %s --help: %v\n%s", action, err, out)
		}
	}
}

// Every flag a command parses is documented with the parser's default.
func TestSchemaDefaultsMatchParsers(t *testing.T) {
	a, _, _ := fleetCLI(t, "")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	old := inspectFlags
	t.Cleanup(func() { inspectFlags = old })
	seen := 0
	for _, c := range schemaCommands {
		if c.Name == "run" || c.Name == "job" && runtime.GOOS == "windows" {
			continue
		}
		lines := [][]string{{c.Name, "--no-such-flag"}}
		if i := slices.IndexFunc(c.Args, func(arg schemaArg) bool { return arg.Name == "ACTION" }); i >= 0 {
			for _, action := range c.Args[i].Enum {
				lines = append(lines, []string{c.Name, action, "--no-such-flag"})
			}
		}
		inspectFlags = func(fs *flag.FlagSet) {
			fs.VisitAll(func(f *flag.Flag) {
				i := slices.IndexFunc(c.Args, func(arg schemaArg) bool { return arg.Name == "--"+f.Name || arg.Short == "-"+f.Name })
				if i < 0 {
					t.Errorf("%s: --%s has no schema entry", fs.Name(), f.Name)
					return
				}
				seen++
				got, want := "", f.DefValue
				if c.Args[i].Default != nil {
					got = fmt.Sprint(c.Args[i].Default)
				}
				if slices.Contains([]string{"false", "0", "0s"}, want) && got == "" {
					return
				}
				if got != want {
					t.Errorf("%s --%s: schema default %q, parser default %q", fs.Name(), f.Name, got, want)
				}
			})
		}
		for _, line := range lines {
			if err := a.dispatch(t.Context(), line); !errors.As(err, new(usageError)) {
				t.Errorf("%q = %v, want a usage error", line, err)
			}
		}
	}
	if seen < 80 {
		t.Errorf("compared only %d flags", seen)
	}
}

func TestOverviewStatusOrder(t *testing.T) {
	_, status, _ := strings.Cut(usage, "\nEXIT STATUS\n")
	var codes []int
	for line := range strings.SplitSeq(status, "\n") {
		if n, err := strconv.Atoi(strings.Fields(line + " x")[0]); err == nil {
			codes = append(codes, n)
		}
	}
	if !slices.IsSorted(codes) || len(codes) != 6 {
		t.Errorf("exit codes %v", codes)
	}
	if !strings.Contains(usage, "sortie nomad start|status|logs|stop") || !strings.Contains(cmdUsage["nomad"], "nomad start|status|logs|stop") {
		t.Error("nomad actions are in another order")
	}
}

// Every environment variable the code reads by name is in the overview or in a command's help.
func TestEnvironmentDocumented(t *testing.T) {
	undocumented := map[string]string{
		"PATH": "standard; read only by the SSH test server",
	}
	// Functions that read a variable named by a parameter or a table instead of a literal.
	dynamic := map[string]string{
		"checkEnvKey": "the operator names the variable with -e",
		"readProfile": "the operator names the variable with -e",
		"readEnvFile": "the operator names the variable with -e",
		"doctorAll":   "profile keys, listed by sortie profiles",
	}
	help := usage
	for _, text := range cmdUsage {
		help += text
	}
	root := filepath.Join("..", "..")
	found := 0
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				return err
			}
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok {
					continue
				}
				var names, ranged []string
				indirect := false
				ast.Inspect(fn, func(n ast.Node) bool {
					switch n := n.(type) {
					case *ast.RangeStmt:
						lit, ok := n.X.(*ast.CompositeLit)
						if !ok {
							break
						}
						for _, e := range lit.Elts {
							if kv, ok := e.(*ast.KeyValueExpr); ok {
								e = kv.Key
							}
							if s, ok := e.(*ast.BasicLit); ok && s.Kind == token.STRING {
								ranged = append(ranged, s.Value)
							}
						}
					case *ast.CallExpr:
						sel, ok := n.Fun.(*ast.SelectorExpr)
						if !ok || sel.Sel.Name != "Getenv" && sel.Sel.Name != "LookupEnv" {
							break
						}
						if s, ok := n.Args[0].(*ast.BasicLit); ok {
							names = append(names, s.Value)
						} else {
							indirect = true
						}
					}
					return true
				})
				if indirect {
					if len(ranged) == 0 && dynamic[fn.Name.Name] == "" {
						t.Errorf("%s: %s reads a variable this test cannot name", path, fn.Name.Name)
					}
					if dynamic[fn.Name.Name] == "" {
						names = append(names, ranged...)
					}
				}
				for _, quoted := range names {
					name, err := strconv.Unquote(quoted)
					if err != nil {
						return err
					}
					found++
					if undocumented[name] == "" && !strings.Contains(help, name) {
						t.Errorf("%s: %s is in no help text", path, name)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if found < 20 {
		t.Errorf("found only %d environment reads", found)
	}
}

// A help token in place of an option's value is that value, as in any command; elsewhere it is help.
func TestComposeActionHelpTokenAsValue(t *testing.T) {
	a, out, _ := fleetCLI(t, "services:\n  w: {backend: ssh, host: box}\n")
	for line, want := range map[string]string{
		"compose init --service -h":               "invalid --service",
		"compose watch --interval --help w . /x":  "--interval expects a duration",
		"compose rolling-update --template -h w":  "invalid --template",
		"compose template save x --file=x -f -h":  "-h: no such file",
		"compose --yes rolling-update -y -f -h w": "-h: no such file",
	} {
		out.Reset()
		if err := a.dispatch(t.Context(), strings.Fields(line)); err == nil || !strings.Contains(err.Error(), want) || out.Len() != 0 {
			t.Errorf("%s = %v, stdout %q; want an error with %q", line, err, out, want)
		}
	}
	for _, line := range []string{"compose init --service x -h", "compose --yes init --help", "compose watch -h", "compose rolling-update w --bogus -h", "compose -f x template -h"} {
		out.Reset()
		if err := a.dispatch(t.Context(), strings.Fields(line)); err != nil || !strings.Contains(out.String(), "Usage: sortie compose ") {
			t.Errorf("%s = %v, stdout %q; want help", line, err, out)
		}
	}
}
