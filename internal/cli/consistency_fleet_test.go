package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

const previewManifest = "services:\n  web: {backend: ssh, host: box, profile: bench}\n"

// fleetCLI has an empty store and runs in a new directory outside any repo.
func fleetCLI(t *testing.T, manifest string) (a *App, out, stderr *bytes.Buffer) {
	t.Helper()
	t.Chdir(t.TempDir())
	out, stderr = &bytes.Buffer{}, &bytes.Buffer{}
	if manifest != "" {
		if err := os.WriteFile("sortie.yaml", []byte(manifest), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return &App{Out: out, Err: stderr, Store: session.Store{Dir: filepath.Join(t.TempDir(), "state")}}, out, stderr
}

func wantUsage(t *testing.T, a *App, args, want string) {
	t.Helper()
	if err := a.dispatch(t.Context(), strings.Fields(args)); !errors.As(err, new(usageError)) || !strings.Contains(err.Error(), want) {
		t.Errorf("%s = %v, want a usage error with %q", args, err, want)
	}
}

func TestBatchLabelsAllMatch(t *testing.T) {
	a, out, _ := fleetCLI(t, "")
	for id, labels := range map[string][]string{"1207-150000": {"a=1", "b=2"}, "1207-150001": {"b=2"}, "1207-150002": {"a=1"}} {
		if err := a.Store.Save(&session.Session{ID: id, Backend: "ssh", Transport: session.TransportSSH, Addr: "box:22", User: "u", Profile: "bench", Labels: labels}); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range []string{"batch --label a=1 --label b=2 --dry-run rm", "batch --label a=1 -y --dry-run rm --label b=2"} {
		out.Reset()
		if err := a.dispatch(t.Context(), strings.Fields(args)); err != nil || out.String() != "1207-150000\twould rm\n" {
			t.Errorf("%s: %q, %v", args, out, err)
		}
	}
	wantUsage(t, a, "batch --label bad --label b=2 --dry-run rm", "--label expects KEY=VALUE")
	wantUsage(t, a, "batch --label b=2 --label= --dry-run rm", "--label expects KEY=VALUE")
	for _, flag := range []string{"--dry-run", "-y", "--parallel=2", "--label a=1"} {
		wantUsage(t, a, "batch --label b=2 exec "+flag+" -- uptime", "before exec")
	}
}

func TestBatchYesShort(t *testing.T) {
	a, _, stderr := fleetCLI(t, "")
	wantUsage(t, a, "batch --label a=1 rm", "--yes")
	for _, args := range []string{"batch --label a=1 -y rm", "batch --label a=1 rm -y"} {
		stderr.Reset()
		if err := a.dispatch(t.Context(), strings.Fields(args)); err != nil || stderr.String() != "no matching sessions\n" {
			t.Errorf("%s: %q, %v", args, stderr, err)
		}
	}
}

// A preview refuses what the launch would refuse from local state alone.
func TestRunDryRunLocalChecks(t *testing.T) {
	a, s, out := streamCmdFixture(t)
	t.Chdir(t.TempDir())
	t.Setenv("SORTIE_BACKEND", "")
	s.Name, s.Profile = "worker", "bench"
	if err := a.Store.Save(s); err != nil {
		t.Fatal(err)
	}
	const ssh = "run --dry-run --backend ssh --host box "
	wantUsage(t, a, ssh+"--replicas 2 bench", "--replicas needs --detach")
	wantUsage(t, a, ssh+"--name worker bench", "occupied session name")
	wantUsage(t, a, ssh+"-d --name worker --replicas 1 bench", "occupied session name")
	for _, args := range []string{ssh + "gauntlet", "run --dry-run --backend grok shell"} {
		if err := a.dispatch(t.Context(), strings.Fields(args)); err == nil || !strings.Contains(err.Error(), "not in a git repo") {
			t.Errorf("%s outside a repo = %v", args, err)
		}
	}
	if out.Len() != 0 {
		t.Errorf("refused previews printed %q", out)
	}
	if err := a.dispatch(t.Context(), strings.Fields(ssh+"--name other bench")); err != nil || out.String() != "other\twould run ssh bench\n" {
		t.Errorf("preview: %q, %v", out, err)
	}
	t.Setenv("SORTIE_SSH_KEY", filepath.Join(t.TempDir(), "missing"))
	if err := a.dispatch(t.Context(), strings.Fields(ssh+"bench")); err == nil || !strings.Contains(err.Error(), "no usable SSH key") {
		t.Errorf("preview without a key = %v", err)
	}
	if all, err := a.Store.List(); err != nil || len(all) != 1 {
		t.Errorf("preview changed the store: %d sessions, %v", len(all), err)
	}
}

// Every empty result names what is missing.
func TestFleetEmptyNotes(t *testing.T) {
	a, out, stderr := fleetCLI(t, previewManifest+"pools:\n  web: {min: 0}\n")
	check := func(args, want string) {
		t.Helper()
		out.Reset()
		stderr.Reset()
		if err := a.dispatch(t.Context(), strings.Fields(args)); err != nil || out.Len() != 0 || stderr.String() != want+"\n" {
			t.Errorf("%s: stdout %q, stderr %q, %v, want %q", args, out, stderr, err, want)
		}
	}
	check("compose template ls", "no saved templates")
	check("compose events", "no recorded events")
	for _, op := range []string{"ps", "logs", "wait", "--yes down", "--yes restart"} {
		check("compose "+op, "no matching sessions")
	}
	cfg, err := readCompose("sortie.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Store.Save(&session.Session{ID: "1207-150000", Name: "web", Backend: "ssh", Transport: session.TransportSSH, Addr: "box:22", User: "u", Profile: "bench", Labels: []string{cfg.project, "compose-slot=web"}}); err != nil {
		t.Fatal(err)
	}
	check("compose up", "every service already has a session; check them with sortie compose ps")
	st := newFleetState()
	st.Desired["web"] = 0
	if err := a.saveFleetState(cfg, st); err != nil {
		t.Fatal(err)
	}
	check("compose up", noActiveReplicas)
	check("compose config", noActiveReplicas)
}

func TestComposeTemplateOptions(t *testing.T) {
	a, out, _ := fleetCLI(t, previewManifest)
	run := func(want string, args ...string) {
		t.Helper()
		out.Reset()
		if err := a.dispatch(t.Context(), args); err != nil || !strings.Contains(out.String(), want) {
			t.Fatalf("%q: %q, %v", args, out, err)
		}
	}
	run("save template", "compose", "template", "save", "a", "--dry-run")
	run("save template", "compose", "--dry-run", "template", "save", "a")
	if _, err := os.Stat(a.Store.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preview wrote a template: %v", err)
	}
	run("Usage: sortie compose template", "compose", "template", "--help")
	if err := os.Rename("sortie.yaml", "x.yaml"); err != nil {
		t.Fatal(err)
	}
	run("saved template", "compose", "template", "save", "b", "-f", "x.yaml")
	run("saved template", "compose", "-f", "x.yaml", "template", "save", "a")
	run("", "compose", "template", "ls")
	if out.String() != "a\nb\n" {
		t.Errorf("template ls = %q", out)
	}
	run(`"target":"a"`, "-o", "json", "compose", "template", "ls")
}

func TestComposeInitOptionOrder(t *testing.T) {
	a, _, _ := fleetCLI(t, "")
	for file, args := range map[string]string{
		"a.yaml": "compose init --non-interactive -f a.yaml",
		"b.yaml": "compose init --file b.yaml --non-interactive",
		"c.yaml": "compose -f c.yaml init --non-interactive",
		"d.yaml": "compose --file=d.yaml init --non-interactive",
	} {
		if err := a.dispatch(t.Context(), strings.Fields(args)); err != nil {
			t.Errorf("%s: %v", args, err)
		}
		if _, err := os.Stat(file); err != nil {
			t.Errorf("%s: %v", args, err)
		}
	}
	if _, err := os.Stat("sortie.yaml"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("init used the default path: %v", err)
	}
	wantUsage(t, a, "compose --yes init", "--yes does not apply to compose init (see sortie compose init --help)")
	wantUsage(t, a, "compose -d init", "-d belongs to compose up")
}

// No session matches, so watch stops before any connection.
func TestComposeWatchOptionOrder(t *testing.T) {
	a, _, _ := fleetCLI(t, previewManifest)
	if err := a.dispatch(t.Context(), strings.Fields("compose template save saved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename("sortie.yaml", "x.yaml"); err != nil {
		t.Fatal(err)
	}
	for _, args := range []string{
		"compose watch -f x.yaml web . sub", "compose watch web . sub --once --file x.yaml", "compose -f x.yaml watch web . sub --once",
		"compose watch --template saved web . sub", "compose --template saved watch web . sub",
	} {
		if err := a.dispatch(t.Context(), strings.Fields(args)); err == nil || err.Error() != "no active sessions for Compose service web" || errors.As(err, new(usageError)) {
			t.Errorf("%s = %v", args, err)
		}
	}
	wantUsage(t, a, "compose -f x.yaml watch --template saved web . sub", "--file and --template cannot be combined")
	wantUsage(t, a, "compose watch web .", "SERVICE LOCAL REMOTE")
}

func TestComposeDetachAndFollow(t *testing.T) {
	a, out, _ := fleetCLI(t, previewManifest)
	if err := a.dispatch(t.Context(), strings.Fields("compose -d --dry-run up")); err != nil || out.String() != "web\twould run ssh bench\n" {
		t.Errorf("compose -d up: %q, %v", out, err)
	}
	wantUsage(t, a, "compose -d ps", "-d belongs to compose up")
	for _, args := range []string{"compose logs -f", "compose logs --follow", "compose --follow logs"} {
		wantUsage(t, a, args, "sortie logs -f NAME")
	}
	wantUsage(t, a, "compose events -f", "compose events --follow")
	for _, op := range []string{"logs", "events"} {
		if err := a.dispatch(t.Context(), []string{"compose", op, "-f", "sortie.yaml"}); err != nil {
			t.Errorf("%s -f FILE: %v", op, err)
		}
	}
}

func TestComposeYesShortAndRollingOptions(t *testing.T) {
	a, _, stderr := fleetCLI(t, "")
	if err := os.WriteFile("x.yaml", []byte(previewManifest), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range []string{"compose -y -f x.yaml down", "compose down -y -f x.yaml"} {
		stderr.Reset()
		if err := a.dispatch(t.Context(), strings.Fields(args)); err != nil || stderr.String() != "no matching sessions\n" {
			t.Errorf("%s: %q, %v", args, stderr, err)
		}
	}
	wantUsage(t, a, "reconcile -f x.yaml -y", "reconcile: true")
	// Each stops at the service check, after the options and the manifest were read.
	for _, args := range []string{
		"-f x.yaml rolling-update web", "-f x.yaml -y --dry-run rolling-update web", "rolling-update -f x.yaml -y web", "rolling-update web --yes --file x.yaml",
	} {
		wantUsage(t, a, "compose "+args, "rolling-update requires a script service")
	}
	wantUsage(t, a, "compose --parallel 2 rolling-update web", "--parallel does not apply to compose rolling-update")
	// Only --yes applies: it takes the project lock, which an earlier holder keeps.
	rolling := "services:\n  web:\n    backend: ssh\n    host: box\n    profile: bench\n    reconcile: true\n    labels: {rolling: \"true\"}\n    healthcheck: {command: \"true\"}\n"
	if err := os.WriteFile("x.yaml", []byte(rolling), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := readCompose("x.yaml")
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := a.lockFleet(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	for args, locks := range map[string]bool{
		"compose rolling-update web -f x.yaml": false, "compose rolling-update web --yes -f x.yaml": true, "compose rolling-update web -y -f x.yaml": true,
		"compose -y -f x.yaml rolling-update web": true, "reconcile -f x.yaml": false, "reconcile -y -f x.yaml": true,
	} {
		err := a.dispatch(t.Context(), strings.Fields(args))
		if got := err != nil && strings.Contains(err.Error(), "lock Compose project"); got != locks {
			t.Errorf("%s = %v, want lock attempt %t", args, err, locks)
		}
	}
}

func TestComposeInvalidYAMLNamesLine(t *testing.T) {
	for body, want := range map[string]string{
		"services:\n  web:\n    profile: bench\n    bogus: 1\n": "4",
		"services:\n  web: {profile: bench}\n---\nother: 1\n":   "one services mapping",
		"": "one services mapping",
	} {
		a, _, _ := fleetCLI(t, body)
		if err := os.WriteFile("sortie.yaml", []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		wantUsage(t, a, "compose config", want)
	}
}

func TestFleetHelpAndSchema(t *testing.T) {
	a, out, _ := fleetCLI(t, "")
	for _, op := range []string{"init", "watch", "rolling-update", "template"} {
		out.Reset()
		if err := a.dispatch(t.Context(), []string{"compose", op, "--help"}); err != nil {
			t.Fatal(err)
		}
		flags, example := strings.Index(out.String(), "--file"), strings.Index(out.String(), "\nExample: sortie compose "+op)
		if flags < 0 || example < flags {
			t.Errorf("compose %s --help: %s", op, out)
		}
	}
	for _, c := range schemaCommands {
		if c.Name != "compose" && c.Name != "batch" {
			continue
		}
		i := slices.IndexFunc(c.Args, func(x schemaArg) bool { return x.Name == "ACTION" })
		for _, op := range c.Args[i].Enum {
			// A known action fails later or not at all, never as unknown.
			args := []string{c.Name, "--dry-run", op}
			if c.Name == "batch" {
				args = []string{"batch", "--label", "a=1", "--dry-run", op}
			}
			err := a.dispatch(t.Context(), args)
			if err != nil && strings.Contains(err.Error(), "unknown") && strings.Contains(err.Error(), "action") {
				t.Errorf("%s %s: %v", c.Name, op, err)
			}
		}
	}
}

// A single launch goes on beside a record that cannot be read, also with a name, so a preview and replicas do, too.
func TestRunBesideUnreadableRecord(t *testing.T) {
	const newer = "1207-155554"
	a, s, out := streamCmdFixture(t)
	t.Chdir(t.TempDir())
	stderr := &bytes.Buffer{}
	a.Err = stderr
	writeNewerRecord(t, a.Store, newer)
	const ssh = "run --backend ssh --host 127.0.0.1:1 "
	for _, tc := range []struct{ args, out string }{
		{"--dry-run bench", "would run ssh bench\n"},
		{"--dry-run -d --replicas 2 bench", "replica-1\twould run ssh bench\nreplica-2\twould run ssh bench\n"},
		{"--dry-run --name worker bench", "worker\twould run ssh bench\n"},
		{"--dry-run -d --name worker --replicas 2 bench", "worker-1\twould run ssh bench\nworker-2\twould run ssh bench\n"},
	} {
		out.Reset()
		stderr.Reset()
		if err := a.dispatch(t.Context(), strings.Fields(ssh+tc.args)); err != nil || out.String() != tc.out {
			t.Errorf("%s: %q, %v", tc.args, out, err)
		}
		if got := stderr.String(); !strings.HasPrefix(got, "warning: session "+newer) || strings.Count(got, "\n") != 1 {
			t.Errorf("%s warned %q, want one line that names %s", tc.args, got, newer)
		}
	}
	real := "run -d --backend ssh --host tester@" + s.Addr + " "
	for _, args := range []string{"--name worker shell", "--name fleet --replicas 2 shell", "--replicas 2 shell"} {
		if err := a.dispatch(t.Context(), strings.Fields(real+args)); err != nil {
			t.Errorf("%s: %v\n%s", args, err, stderr)
		}
	}
	for _, args := range []string{"--dry-run --name worker shell", "--dry-run --name fleet --replicas 2 shell"} {
		wantUsage(t, a, real+args, "occupied session name")
	}
	a.Store.Dir = filepath.Join(a.Store.Dir, newer+".json") // no directory
	if err := a.dispatch(t.Context(), strings.Fields(ssh+"--dry-run bench")); err == nil || !strings.Contains(err.Error(), "session store") {
		t.Errorf("preview without a usable store: %v", err)
	}
}

// Uploads run in order, so a later one can go inside a directory an earlier one made. Replicas on one server run at
// once and cannot share a destination.
func TestRunNestedUploads(t *testing.T) {
	a, s, out := streamCmdFixture(t)
	t.Chdir(t.TempDir())
	if err := os.Mkdir("src", 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"src/main", "conf"} {
		if err := os.WriteFile(name, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ssh := "run -d --backend ssh --host tester@" + s.Addr + " "
	const nested = "--upload src:~/app --upload conf:app/etc/conf shell"
	if err := a.dispatch(t.Context(), strings.Fields(ssh+"--dry-run "+nested)); err != nil {
		t.Errorf("--dry-run %s: %v", nested, err)
	}
	for _, args := range []string{
		"--upload src:new --upload conf:~/new shell", "--upload conf:new/conf --upload src:new shell", "--replicas 2 " + nested,
	} {
		wantUsage(t, a, ssh+"--dry-run "+args, "overlapping upload destinations")
	}
	requireSyncTools(t)
	if err := a.dispatch(t.Context(), strings.Fields(ssh+nested)); err != nil {
		t.Errorf("%s: %v", nested, err)
	}
	out.Reset()
	if err := a.streamCmd(t.Context(), s, "cat app/main app/etc/conf"); err != nil || out.String() != "src/mainconf" {
		t.Errorf("uploaded %q, %v", out, err)
	}
}
