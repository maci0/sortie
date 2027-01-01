package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func TestExecFirstWord(t *testing.T) {
	a, s, out := streamCmdFixture(t)
	t.Chdir(t.TempDir())
	s.Name, s.Profile = "worker", "bench"
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	refuse := func(code int, want string, args ...string) {
		t.Helper()
		out.Reset()
		err := a.dispatch(t.Context(), args)
		if _, got := errorKindOf(err); err == nil || got != code || err.Error() != want || out.Len() != 0 {
			t.Errorf("%q = %v (exit %d), stdout %q, want %q (exit %d)", args, err, got, out, want, code)
		}
	}
	refuseUnmatched := func(cmd string) {
		t.Helper()
		for _, word := range []string{"wroker", "echo", "TOKEN=secret", "20260101-000000", "0101-000000", "./run.sh"} {
			for _, rest := range [][]string{nil, {"echo", "ran"}, {"--", "echo", "ran"}} {
				args := append([]string{cmd, word}, rest...)
				refuse(1, "no such session; for the default session use sortie "+cmd+" -- COMMAND", args...)
				if kind, _ := errorKindOf(a.dispatch(t.Context(), args)); kind != kindNotFound {
					t.Errorf("%q: kind %q", args, kind)
				}
			}
		}
	}
	for _, cmd := range []string{"exec", "ssh"} {
		refuse(2, errEmptyID.Error()+" (see sortie "+cmd+" --help)", cmd, "", "echo", "ran")
		refuse(2, errEmptyID.Error()+" (see sortie "+cmd+" --help)", cmd, "")
		refuseUnmatched(cmd)
		refuse(2, "unknown flag --bogus (see sortie "+cmd+" --help)", cmd, "--bogus=secret", "worker")
	}
	refuse(2, errEmptyID.Error()+" (see sortie exec --help)", "exec", "-i", "", "echo", "ran")
	refuse(2, "unknown flag --ttyy; did you mean --tty? (see sortie exec --help)", "exec", "--ttyy", "web", "ls")
	for _, args := range [][]string{{"exec"}, {"exec", "--"}, {"exec", "worker"}, {"exec", "-it", "worker"}, {"exec", "-it"}} {
		refuse(2, "exec needs a COMMAND (see sortie exec --help)", args...)
	}
	for _, args := range [][]string{{"ssh"}, {"ssh", "--"}, {"ssh", "worker"}} {
		refuse(1, "ssh with no command needs a terminal; give a COMMAND (sortie ssh "+s.ID+" COMMAND)", args...)
	}
	refuse(1, "exec -t needs a terminal", "exec", "-it", "worker", "echo", "ran")

	for _, line := range []string{"exec worker echo ran", "exec worker -- echo ran", "exec -i -- echo ran", "exec -- echo ran", "ssh worker echo ran", "ssh worker -- echo ran", "exec " + s.ID + " echo ran", "ssh -- echo ran"} {
		out.Reset()
		if err := a.dispatch(t.Context(), strings.Fields(line)); err != nil || out.String() != "ran\n" {
			t.Errorf("%s: %q, %v", line, out, err)
		}
	}
	// After "--" an empty word is part of the command.
	if err := a.dispatch(t.Context(), []string{"exec", "--", "", "true"}); err != nil {
		t.Errorf("exec -- '' true = %v", err)
	}
	for _, cmd := range []string{"exec", "ssh"} {
		out.Reset()
		if err := a.dispatch(t.Context(), []string{cmd, "--help"}); err != nil || !strings.Contains(out.String(), firstWordHelp) {
			t.Errorf("%s --help: %v\n%s", cmd, err, out)
		}
	}

	other := *s
	other.ID, other.Name = "1207-150001", "other"
	if err := a.Store.SaveNew(&other); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"exec", "ssh"} {
		refuse(2, errEmptyID.Error()+" (see sortie "+cmd+" --help)", cmd, "", "echo", "ran")
		refuseUnmatched(cmd)
		refuse(1, "2 sessions and no repo to pick by; give an ID (see sortie ls)", cmd, "--", "echo", "ran")
		out.Reset()
		if err := a.dispatch(t.Context(), []string{cmd, "other", "echo", "ran"}); err != nil || out.String() != "ran\n" {
			t.Errorf("%s other: %q, %v", cmd, out, err)
		}
	}
}

func TestComposeFollowHint(t *testing.T) {
	a, _, _ := fleetCLI(t, previewManifest)
	if err := os.Mkdir("web", 0o700); err != nil {
		t.Fatal(err)
	}
	for _, args := range []string{"compose logs -f worker", "compose logs -f web", "compose logs -f"} {
		wantUsage(t, a, args, "sortie logs -f NAME")
	}
	wantUsage(t, a, "compose events -f worker", "compose events --follow")
	if err := os.WriteFile("fleet", []byte(previewManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range []string{"compose -f fleet logs", "compose logs -f fleet"} {
		if err := a.dispatch(t.Context(), strings.Fields(args)); err != nil {
			t.Errorf("%s = %v", args, err)
		}
	}
	for _, args := range []string{"compose logs -f absent.yaml", "compose -f absent logs"} {
		if err := a.dispatch(t.Context(), strings.Fields(args)); err == nil || !strings.Contains(err.Error(), "no such file") {
			t.Errorf("%s = %v", args, err)
		}
	}
}

func TestHelpTopicNeedsName(t *testing.T) {
	a, out, _ := emptyApp(t)
	for topic, names := range map[string]string{
		"backend": "agy, grok, provider, runpod, ssh", "rendezvous": "tailcat, ntfy, gitref, tailnet, boot", "profile": strings.Join(launchProfiles(), ", "),
	} {
		wantUsage(t, a, "help "+topic, "help "+topic+" needs a NAME: "+names)
		for name := range strings.SplitSeq(names, ", ") {
			if err := a.dispatch(t.Context(), []string{"help", topic, name}); err != nil {
				t.Errorf("help %s %s = %v", topic, name, err)
			}
		}
	}
	if !strings.Contains(out.String(), "--backend=ssh") {
		t.Errorf("topic help: %s", out)
	}
}

func TestManifestDurationUnits(t *testing.T) {
	const web = "services:\n  web:\n    backend: ssh\n    host: box\n    profile: bench\n"
	for manifest, line := range map[string]string{
		web + "    timeout: 1w\n": "6",
		web + "    ttl: 30\n":     "6",
		web + "    healthcheck:\n      command: x\n      interval: soon\n":     "8",
		web + "    healthcheck:\n      command: x\n      timeout: 1w\n":        "8",
		web + "pools:\n  web:\n    idle_after: 1w\n":                           "8",
		web + "    bogus: 1\n    timeout: 1w\n":                                "7",
		"services:\n  a: {profile: bench, ttl: 1w}\n  b: {timeout: 2 weeks}\n": "2, 3",
	} {
		a, _, _ := fleetCLI(t, manifest)
		noun := "line "
		if strings.Contains(line, ",") {
			noun = "lines "
		}
		wantUsage(t, a, "compose config", "invalid compose file: bad duration, "+durationUnits+" ("+noun+line+";")
	}
	a, _, _ := fleetCLI(t, web+"    replicas: many\n")
	wantUsage(t, a, "compose config", "known fields (line 6; see")
	a, _, _ = fleetCLI(t, "services:\n  w: {backend: ssh, host: box, profile: nosuch}\n")
	wantUsage(t, a, "compose config", "w: unknown profile")
}

// The schema marks exactly the operands a command refuses to run without.
func TestSchemaRequiredArgs(t *testing.T) {
	// The ID is required by one action or in place of --scan, as its description says.
	conditional := map[string][]string{
		"archive": {"save"}, "artifacts": {"pull"}, "job": {"stop"}, "recover": {},
	}
	a, _, _ := emptyApp(t)
	fakeSleep(t, a, func(context.Context, time.Duration) error { return context.Canceled }) // events follows until stopped
	for _, c := range schemaCommands {
		required := slices.ContainsFunc(c.Args, func(arg schemaArg) bool { return arg.Required })
		i := slices.IndexFunc(c.Args, func(arg schemaArg) bool { return arg.Name == "ID" })
		if !required && i < 0 {
			continue // no ID, and it may reach the network
		}
		err := a.dispatch(t.Context(), []string{c.Name})
		if required && !errors.As(err, new(usageError)) {
			t.Errorf("%s without its required arguments = %v, want a usage error", c.Name, err)
		}
		if i < 0 {
			continue
		}
		id := c.Args[i]
		if action, ok := conditional[c.Name]; ok {
			if id.Required || !strings.Contains(id.Description, "required") && c.Name != "job" {
				t.Errorf("%s ID: %+v", c.Name, id)
			}
			if err := a.dispatch(t.Context(), append([]string{c.Name}, action...)); !errors.As(err, new(usageError)) {
				t.Errorf("%s %q without an ID = %v, want a usage error", c.Name, action, err)
			}
			continue
		}
		if id.Required && strings.Contains(id.Description, "newest") {
			t.Errorf("%s: a required ID has no default: %s", c.Name, id.Description)
		}
		if !required && errors.As(err, new(usageError)) {
			t.Errorf("%s: the ID is optional, but no arguments gave %v", c.Name, err)
		}
	}
	required := map[string][]string{}
	for _, c := range schemaCommands {
		for _, arg := range c.Args {
			if arg.Required {
				required[c.Name] = append(required[c.Name], arg.Name)
			}
		}
	}
	want := map[string][]string{
		"archive": {"ACTION"}, "artifacts": {"ACTION"}, "agent": {"ACTION"}, "batch": {"--label", "ACTION"}, "cache": {"ACTION"}, "cache-save": {"ID"},
		"completion": {"SHELL_OR_SOURCE"}, "compose": {"ACTION"}, "context": {"ACTION"}, "cp": {"SOURCE", "DEST"}, "drain": {"ID"},
		"exec": {"COMMAND"}, "export": {"ID", "DEST"}, "job": {"ACTION"}, "keepalive": {"ID"}, "lock": {"PROFILE"}, "node": {"ACTION"},
		"nomad": {"ACTION"}, "mux": {"ACTION"}, "port": {"LOCAL:REMOTE"}, "rename": {"ID", "NAME"}, "screenshot": {"FILE"}, "run": {"PROFILE"}, "service": {"ACTION"}, "session": {"ACTION", "ID_OR_FILE"},
		"skill": {"ACTION"}, "supervisor": {"ACTION"}, "sync": {"ID", "LOCAL", "REMOTE"}, "system": {"ACTION"},
	}
	for _, c := range schemaCommands {
		if !slices.Equal(required[c.Name], want[c.Name]) {
			t.Errorf("%s requires %q, want %q", c.Name, required[c.Name], want[c.Name])
		}
	}
	wantUsage(t, a, "artifacts pull web", "artifacts pull needs ID DEST")
	wantUsage(t, a, "export web", "export needs ID DEST")
	wantUsage(t, a, "schema ls x", "schema takes at most one command")
}

func TestJSONPreviewsAreMarked(t *testing.T) {
	a, out, _ := fleetCLI(t, previewManifest)
	t.Setenv("SORTIE_BACKEND", "")
	cfg, err := readCompose("sortie.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Store.SaveNew(&session.Session{ID: "1207-150000", Name: "web", Backend: "ssh", Transport: session.TransportSSH, Addr: "127.0.0.1:1", User: "u", Profile: "bench", Labels: []string{cfg.project, "compose-slot=web", "a=1"}}); err != nil {
		t.Fatal(err)
	}
	// run --dry-run checks the SSH key.
	key, _, err := newDeployKey("1207-150000")
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(keyPath, key, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SORTIE_SSH_KEY", keyPath)
	const opted = "services:\n  roll:\n    backend: ssh\n    host: box\n    profile: bench\n    reconcile: true\n    labels: {rolling: \"true\"}\n    healthcheck: {command: \"true\"}\n"
	for _, file := range []string{"reconcile.yaml", "rolling.yaml"} {
		if err := os.WriteFile(file, []byte(opted), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if cfg, err = readCompose("rolling.yaml"); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.SaveNew(&session.Session{ID: "1207-150001", Name: "roll", Backend: "ssh", Transport: session.TransportSSH, Addr: "127.0.0.1:1", User: "u", Profile: "bench", Labels: []string{cfg.project, "compose-slot=roll"}}); err != nil {
		t.Fatal(err)
	}
	outputs := func(name string) []schemaField {
		c := schemaFor(t, name)
		if fields, ok := c.Extensions["x-dry-run-output"].([]schemaField); ok {
			return fields
		}
		return c.OutputFields
	}
	for line, want := range map[string]string{
		"batch --label a=1 --dry-run stop":                "true",
		"batch --label a=2 --dry-run stop":                "true",
		"batch --label a=2 stop":                          "false",
		"compose --dry-run down":                          "true",
		"compose --dry-run scale web=2":                   "true",
		"compose config":                                  "true",
		"compose template ls":                             "false",
		"compose events":                                  "false",
		"compose -f rolling.yaml rolling-update roll":     "true",
		"reconcile -f reconcile.yaml":                     "true",
		"run --dry-run --backend ssh --host box -d bench": "true",
		"rm --dry-run web":                                "true",
		"prune":                                           "true",
		"prune --dry-run":                                 "true",
	} {
		out.Reset()
		if err := a.dispatch(t.Context(), append([]string{"-o", "json"}, strings.Fields(line)...)); err != nil {
			t.Errorf("%s = %v", line, err)
			continue
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil || string(doc["dry_run"]) != want {
			t.Errorf("%s: %s, want dry_run %s", line, out, want)
		}
		if got, want := keys(doc), fieldNames(outputs(strings.Fields(line)[0])); !slices.Equal(got, want) {
			t.Errorf("%s fields %v, schema declares %v", line, got, want)
		}
	}
}

func TestComposeChecksOperandBeforeYes(t *testing.T) {
	a, _, _ := fleetCLI(t, previewManifest)
	wantUsage(t, a, "compose scale worker", "scale expects SERVICE=N")
	wantUsage(t, a, "compose scale nope=3", "unknown Compose service")
	wantUsage(t, a, "compose restart nope", "unknown Compose service")
	for _, args := range []string{"scale web=3", "restart web", "restart", "down"} {
		wantUsage(t, a, "compose "+args, "use --yes to apply")
	}
}

func TestListNoMatchNote(t *testing.T) {
	a, out, stderr := emptyApp(t)
	check := func(line, want string) {
		t.Helper()
		out.Reset()
		stderr.Reset()
		if err := a.dispatch(t.Context(), strings.Fields(line)); err != nil || out.Len() != 0 || !strings.HasSuffix(stderr.String(), want+"\n") {
			t.Errorf("%s: stdout %q, stderr %q, %v, want %q", line, out, stderr, err, want)
		}
	}
	check("ls -f name=we", "no sessions")
	if err := a.Store.SaveNew(&session.Session{ID: "1207-150000", Name: "web", Backend: "ssh", Transport: session.TransportSSH, Addr: "127.0.0.1:1", User: "u", Profile: "bench"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SORTIE_SSH_KEY", filepath.Join(t.TempDir(), "missing"))
	for _, filter := range []string{"-f name=we", "-f backend=grok", "-f profile=ray", "-f label=a", "-f status=running", "-f status=running -f status=stopped", "--all=false"} {
		check("ls "+filter, "no matching sessions")
	}
}

func TestEventsHelpShowsDefaults(t *testing.T) {
	if !strings.Contains(usage, "sortie events [--follow=false] [ID]") || !strings.Contains(cmdUsage["events"], "[--follow=false]") {
		t.Error("events usage hides that following is the default")
	}
	if !strings.Contains(strings.Join(strings.Fields(cmdUsage["compose"]), " "), "recorded ones (default false)") {
		t.Error("compose help does not give its --follow default")
	}
}

// An empty operand, such as a script's unset "$DIR", never selects a default.
func TestEmptyOperandRefused(t *testing.T) {
	a, _, _ := fleetCLI(t, previewManifest)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	if err := a.Store.SaveNew(&session.Session{ID: "1207-150000", Name: "web", Backend: "ssh", Transport: session.TransportSSH, Addr: "127.0.0.1:1", User: "u", Profile: "bench"}); err != nil {
		t.Fatal(err)
	}
	// "@" stands for the empty operand.
	for _, line := range []string{
		"skill install @", "export web @", "export @ out", "artifacts pull web @", "artifacts pull @ out", "artifacts ls @",
		"sync @ . sub", "sync web @ sub", "sync web . @", "cache-save @", "cache-save web @", "cp web:/a @", "cp @ web:/a", "cp @ @",
		"archive save @", "archive ls @", "context use @", "context show @", "session export @", "session import @", "session recover @",
		"compose template save @", "compose template @", "compose restart @ --dry-run", "compose scale @ --dry-run", "compose rolling-update @",
		"compose watch @ . sub", "compose watch web @ sub", "compose watch web . @", "compose @", "config @", "reconcile @",
		"node drain @", "node stats @", "port @ 1:2", "port web @", "drain @", "job run @", "job wait @", "job stop @", "nomad @",
		"rename @ x", "rename web @", "lock @", "run --dry-run @", "schema @", "help @", "help profile @", "completion @", "supervisor @", "service @", "service install @", "service run @", "cache @", "system @",
		"attach @", "status @", "pull @", "logs @", "wait @", "rm @", "ssh @", "exec @ true", "ls @", "inspect @", "stats @", "top @", "diff @",
		"start @", "stop @", "restart @", "resume @", "git-login @", "keepalive @", "health @", "snapshot @", "diagnose @", "history @", "events @", "audit @", "journal @", "recover @",
	} {
		args := strings.Fields(line)
		for i := range args {
			args[i] = strings.TrimPrefix(args[i], "@")
		}
		if err := a.dispatch(t.Context(), args); !errors.As(err, new(usageError)) {
			t.Errorf("%q = %v, want a usage error", args, err)
		}
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Errorf("an empty operand wrote %v, %v", entries, err)
	}
}

func TestEmptyManifestFlag(t *testing.T) {
	const manifest = "services:\n  web: {backend: ssh, host: box, profile: bench, reconcile: true}\n"
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a, out, _ := fleetCLI(t, manifest)
	commands := [][]string{{"config"}, {"reconcile", "--yes"}, {"compose", "--yes", "down"}}
	for _, action := range composeActions {
		commands = append(commands, []string{"compose", action})
	}
	for _, command := range commands {
		for _, empty := range [][]string{{"--file", ""}, {"--file="}, {"-f", ""}, {"-f="}, {"--template", ""}, {"--template="}} {
			flagName, _, _ := strings.Cut(empty[0], "=")
			last := command[len(command)-1]
			if flagName == "--template" && command[0] == "config" {
				continue // config has no --template
			}
			lines := [][]string{slices.Concat(command, empty)}
			if command[0] == "compose" {
				if flagName == "--template" && (last == "init" || last == "template") {
					lines = nil // only the options before the action include --template
				}
				lines = append(lines, slices.Concat([]string{"compose"}, empty, command[1:]))
			}
			for _, args := range lines {
				out.Reset()
				err := a.dispatch(t.Context(), args)
				if _, code := errorKindOf(err); code != 2 || !strings.HasPrefix(err.Error(), flagName+" needs a value") || out.Len() != 0 {
					t.Errorf("%q = %v (exit %d), stdout %q, want %s needs a value", args, err, code, out, flagName)
				}
			}
		}
	}

	if err := os.WriteFile("other.yaml", []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"config", "config -f other.yaml", "compose config", "compose --file other.yaml config", "compose config -f other.yaml",
		"compose --yes down", "reconcile", "reconcile --file other.yaml", "compose --file other.yaml template save saved",
		"compose --template saved config", "reconcile --template saved", "compose init --file new.yaml --non-interactive",
	} {
		if err := a.dispatch(t.Context(), strings.Fields(line)); err != nil {
			t.Errorf("%s = %v", line, err)
		}
	}
}

// An explicit empty selector must not widen or change the set of sessions.
func TestEmptySelectorFlags(t *testing.T) {
	a, out, _ := fleetCLI(t, "")
	for _, args := range [][]string{
		{"batch", "--yes", "--label", "", "rm"},
		{"batch", "--yes", "--label", "a=1", "rm", "--label="},
		{"ls", "-f", ""},
		{"ls", "--filter="},
		{"ls", "--filter", "label="},
		{"doctor", "--backend="},
		{"doctor", "--host", ""},
		{"doctor", "--provider="},
		{"logs", "--tail", ""},
		{"rm", ""},
		{"events", ""},
	} {
		err := a.dispatch(t.Context(), args)
		if _, code := errorKindOf(err); err == nil || code != 2 || out.Len() != 0 {
			t.Errorf("%q = %v (exit %d), stdout %q, want exit 2", args, err, code, out)
		}
	}
}
