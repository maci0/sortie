package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
)

func wantRunUsage(t *testing.T, line, want string) {
	t.Helper()
	if _, err := parseRunFlags(strings.Fields(line)); !errors.As(err, new(usageError)) || err.Error() != want {
		t.Errorf("run %s = %v, want usage error %q", line, err, want)
	}
}

// profileArgs must refuse what the scripts refuse or ignore, and nothing else.
func TestProfileArgsMatchScripts(t *testing.T) {
	samples := [][]string{nil, {"x"}, {"x.py"}, {"a", "b", "1", "2"}, {"x.py", "b", "1", "2", "3"}}
	rules := []struct {
		text string
		ok   func(args []string) bool
	}{
		{"port > 65535 || $# )); then", noArgs.ok},
		{"if (($#)); then", noArgs.ok},
		{"ignoring arguments", noArgs.ok},
		{"if [[ $# != 4 ]]; then", func(args []string) bool { return len(args) == 4 }},
		{"if (($# == 0)); then", func(args []string) bool { return len(args) > 0 }},
		{"if (( $# == 0 )) || [[ $1 != *.py ", func(args []string) bool { return len(args) > 0 && strings.HasSuffix(args[0], ".py") }},
	}
	anyArgs := []string{remote.ProfileK0s, remote.ProfileNomad, remote.ProfileGHRunner}
	for _, name := range remote.Profiles() {
		script, ok := remote.ProfileScript(name)
		if !ok {
			continue // gauntlet, shell and custom have no script of their own
		}
		matched := 0
		for _, rule := range rules {
			if !bytes.Contains(script, []byte(rule.text)) {
				continue
			}
			matched++
			for _, args := range samples {
				if err := checkProfileArgs(name, args, true); (err == nil) != rule.ok(args) {
					t.Errorf("%s %q = %v, the script says accepted = %t", name, args, err, rule.ok(args))
				}
			}
		}
		if _, checked := profileArgs[name]; matched > 1 || matched == 0 && (checked || !slices.Contains(anyArgs, name)) {
			t.Errorf("%s: %d known argument checks in its script, in profileArgs: %t", name, matched, checked)
		}
	}
}

func TestProfileArgsRefusedLocally(t *testing.T) {
	t.Setenv("SORTIE_BACKEND", "")
	for line, want := range map[string]string{
		"-d redis --name=x":            "the redis profile takes no arguments; options go before PROFILE",
		"ollama --rm":                  "the ollama profile takes no arguments; options go before PROFILE",
		"paseo -d":                     "the paseo profile takes no arguments; options go before PROFILE",
		"redis --help":                 "the redis profile takes no arguments; options go before PROFILE",
		"redis -keep":                  "the redis profile takes no arguments; options go before PROFILE",
		"docker hunter2":               "the docker profile takes no arguments",
		"vllm --hunter2":               "the vllm profile takes no arguments",
		"shell -- x":                   "the shell profile takes no arguments",
		"geekbench x":                  "the geekbench profile takes no arguments",
		"bench --geekbench-only x":     "the bench profile needs [--geekbench-only]",
		"blender a.blend":              "the blender profile needs SCENE.blend OUTPUT_DIR FIRST_FRAME LAST_FRAME",
		"buildkit":                     "the buildkit profile needs BUILDCTL_BUILD_FLAGS...",
		"ray --name=x task.py":         "the ray profile needs SCRIPT.py [ARGS...]; options go before PROFILE",
		"-d --replicas 2 redis -l a=b": "the redis profile takes no arguments; options go before PROFILE",
	} {
		name := strings.Fields(strings.TrimPrefix(want, "the "))[0]
		wantRunUsage(t, line, want+" (see sortie help profile "+name+")")
	}
	for _, line := range []string{"redis", "bench --geekbench-only", "blender /a.blend /out 1 2", "buildkit --name=x", "ray t.py --name=x", "k0s --name=x", "./x.sh --name=x", "gauntlet --name=x"} {
		if _, err := parseRunFlags(strings.Fields(line)); err != nil {
			t.Errorf("run %s: %v", line, err)
		}
	}
}

func TestProfileArgsRefusedOnEveryPath(t *testing.T) {
	a, out, _ := fleetCLI(t, "services:\n  web: {backend: ssh, host: box, profile: redis, args: [-p]}\n")
	for _, args := range []string{"compose up", "compose --dry-run up", "compose config", "run --dry-run redis x", "run -d --replicas 2 redis x"} {
		wantUsage(t, a, args, "the redis profile takes no arguments")
	}
	// A manifest has no words before PROFILE.
	if err := a.dispatch(t.Context(), []string{"compose", "config"}); err == nil || strings.Contains(err.Error(), "before PROFILE") {
		t.Errorf("compose config = %v", err)
	}
	if all, err := a.Store.List(); err != nil || len(all) != 0 || out.Len() != 0 {
		t.Errorf("%d sessions, %v, output %q", len(all), err, out)
	}
	// A manifest from before the check must not trap its running machines.
	for _, args := range []string{"compose ps", "compose logs", "compose --dry-run down", "compose --yes down"} {
		if err := a.dispatch(t.Context(), strings.Fields(args)); err != nil {
			t.Errorf("%s: %v", args, err)
		}
	}
	// doctor names a profile without its arguments.
	if err := a.dispatch(t.Context(), strings.Fields("doctor --backend ssh --profile blender")); errors.As(err, new(usageError)) {
		t.Errorf("doctor --profile blender = %v", err)
	}
	for name, want := range map[string]string{"paseo": "[OPTIONS] paseo\n", "blender": "blender SCENE.blend ", "k0s": "k0s [ARGS...]\n"} {
		out.Reset()
		if err := a.dispatch(t.Context(), []string{"help", "profile", name}); err != nil || !strings.Contains(out.String(), want) {
			t.Errorf("help profile %s: %q, %v", name, out, err)
		}
	}
}

// Arguments a profile refuses stop a launch, not the services that already run.
func TestProfileArgsOfRunningFleet(t *testing.T) {
	a, out, stderr := fleetCLI(t, "services:\n  web: {backend: ssh, host: box, profile: redis, args: [x], replicas: 2}\n")
	fakeSleep(t, a, func(ctx context.Context, _ time.Duration) error { return ctx.Err() })
	cfg, err := readCompose("sortie.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for id, name := range map[string]string{"1207-150000": "web-1", "1207-150001": "web-2"} {
		if err := a.Store.SaveNew(&session.Session{ID: id, Name: name, Backend: "ssh", Transport: session.TransportSSH, Addr: "127.0.0.1:1", User: "u", Profile: "redis", Labels: []string{cfg.project, "compose-slot=" + name}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, line := range []string{"compose config", "compose template save x", "compose --dry-run scale web=3", "compose --yes scale web=3"} {
		wantUsage(t, a, line, "the redis profile takes no arguments")
	}
	out.Reset()
	if err := a.dispatch(t.Context(), strings.Fields("compose --dry-run scale web=1")); err != nil || !strings.Contains(out.String(), "web-2\twould rm") {
		t.Errorf("scale down preview: %q, %v", out, err)
	}
	if err := a.dispatch(t.Context(), strings.Fields("compose up")); err != nil || !strings.Contains(stderr.String(), "every service already has a session") {
		t.Errorf("up: %q, %v", stderr, err)
	}
	// The machine is unreachable, so the removal itself fails.
	if err := a.dispatch(t.Context(), strings.Fields("compose --yes scale web=1")); err == nil || err.Error() != "1 of 1 operations failed" && err.Error() != "1 of 2 operations failed" {
		t.Errorf("scale down: %v", err)
	}
}

// Every destination that copyPath refuses after the workload is refused before it.
func TestRunDownloadDestinations(t *testing.T) {
	a, _, _ := fleetCLI(t, "")
	t.Setenv("SORTIE_BACKEND", "")
	if err := os.Mkdir("dir", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("file", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"run ", "run --dry-run "} {
		for line, want := range map[string]string{
			"--download a:new --download b:new":   "overlapping download destinations",
			"--download a:new --download b:./new": "overlapping download destinations",
			"--download a:new/x --download b:new": "overlapping download destinations",
			"--download a:dir":                    "dir already exists; the destination must be new",
			"--download a:dir/":                   "dir already exists; the destination must be new",
			"--download a:file":                   "file already exists; the destination must be new",
			"--download a:.":                      "already exists; the destination must be new",
			"--download a:file/x":                 "download: ",
			"--download ~:new":                    "specify a remote file or subdirectory",
		} {
			if err := a.dispatch(t.Context(), strings.Fields(mode+"--backend ssh --host box "+line+" bench")); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s%s = %v, want %q", mode, line, err, want)
			}
		}
	}
	if err := checkDownloads([]transfer{{"new", "a"}, {"dir/new", "b"}, {"more/deep/new", "c"}, {"new/x", "d"}}); err != nil {
		t.Errorf("new destinations: %v", err)
	}
	// Symlinked ancestor directories reaching the same destination must be caught before launch.
	if err := os.Symlink("dir", "dirlink"); err == nil {
		for _, mode := range []string{"run ", "run --dry-run "} {
			for _, line := range []string{
				"--download a:dir/out --download b:dirlink/out",
				"--download a:dirlink/sub/out --download b:dir/sub/out",
				"--download a:dir/sub/file --download b:dirlink/sub",
			} {
				if err := a.dispatch(t.Context(), strings.Fields(mode+"--backend ssh --host box "+line+" bench")); err == nil || !strings.Contains(err.Error(), "overlapping download destinations") {
					t.Errorf("%s%s = %v, want overlapping download destinations", mode, line, err)
				}
			}
		}
		if err := checkDownloads([]transfer{{"dir/sub", "a"}, {"dirlink/sub/file", "b"}}); err != nil {
			t.Errorf("ordered nested symlink download: %v", err)
		}
		if err := os.Symlink("missing-target", "brokenlink"); err == nil {
			if err := checkDownloads([]transfer{{"brokenlink/out", "a"}}); err == nil {
				t.Errorf("broken ancestor symlink accepted")
			}
		}
	}
}

func TestRunShortOptionValues(t *testing.T) {
	t.Setenv("SORTIE_BACKEND", "")
	for line, want := range map[string]runFlags{
		"-p80:81 k0s":             {publish: []string{"80:81"}},
		"-p=80:81 k0s":            {publish: []string{"80:81"}},
		"-dp 80:81 -p82:83 k0s":   {detach: true, publish: []string{"80:81", "82:83"}},
		"-ditp=80:81 k0s":         {detach: true, publish: []string{"80:81"}},
		"-lrole=x -dl a=b k0s":    {detach: true, labels: []string{"role=x", "a=b"}},
		"-w/x -ePATH -e=PATH k0s": {workdir: "/x", env: []string{"PATH", "PATH"}},
		"-dit k0s":                {detach: true},
		"-d=true k0s":             {detach: true},
		"-d --detach=false k0s":   {},
		"-it=true --rm=true k0s":  {autoRemove: true},
		"--rm=false --keep k0s":   {keep: true},
		"-label=role=x k0s":       {labels: []string{"role=x"}},
		"-label role=x -rm k0s":   {labels: []string{"role=x"}, autoRemove: true},
		"-detach -workdir=/x k0s": {detach: true, workdir: "/x"},
		"-detach=false -keep k0s": {keep: true},
	} {
		f, err := parseRunFlags(strings.Fields(line))
		if err != nil || f.detach != want.detach || f.autoRemove != want.autoRemove || f.keep != want.keep || f.workdir != want.workdir ||
			!slices.Equal(f.publish, want.publish) || !slices.Equal(f.labels, want.labels) || !slices.Equal(f.env, want.env) || f.profile != "k0s" {
			t.Errorf("run %s = %+v, %v", line, f, err)
		}
	}
	const unknown = "unknown flag; options go before PROFILE (see sortie run --help)"
	for line, want := range map[string]string{
		"-dx80 k0s":        unknown,
		"-xp80:80 k0s":     unknown,
		"-dp":              "--publish needs a value",
		"-w= k0s":          "--workdir needs a value",
		"--rm=hunter2 k0s": "--rm expects true or false",
		"-ttl x k0s":       "--ttl needs a positive duration; use units such as 30m, 12h or 7d",
		"-label":           "--label needs a value",
		"-d= k0s":          "--detach expects true or false",
	} {
		wantRunUsage(t, line, want)
	}
}

func TestRunOptionErrorsNameTheOption(t *testing.T) {
	t.Setenv("SORTIE_BACKEND", "")
	for line, want := range map[string]string{
		"--replicas 257 k0s":                "--replicas expects 1-256",
		"--parallel 33 k0s":                 "--parallel expects 1-32",
		"-d --parallel 2 k0s":               "--parallel needs --replicas",
		"--timeout x k0s":                   "--timeout needs a positive duration; use units such as 30m, 12h or 7d",
		"--ttl 0d k0s":                      "--ttl needs a positive duration; use units such as 30m, 12h or 7d",
		"--upload hunter2 k0s":              "--upload expects LOCAL:REMOTE",
		"--download hunter2 k0s":            "--download expects REMOTE:LOCAL",
		"-p hunter2 k0s":                    "--publish expects LOCAL:REMOTE ports in 1-65535",
		"-p 80:81 -p 080:82 k0s":            "--publish names the same local port twice",
		"--rendezvous hunter2 k0s":          "--rendezvous expects tailcat, ntfy, gitref, tailnet or boot",
		"--pull hunter2 --image alpine k0s": "--pull expects always, missing or never",
		"--restart hunter2 -d k0s":          "--restart expects no or on-failure",

		"-d --replicas=2 --restart=on-failure k0s": "--restart=on-failure applies to one workload, not --replicas",
		"-d --replicas=2 --ttl 1h k0s":             "--ttl applies to one workload, not --replicas",
		"-d --replicas=2 --timeout 1h k0s":         "--timeout applies to one workload, not --replicas",
		"-d --replicas=2 -p 80:80 k0s":             "--publish applies to one workload, not --replicas",
		"-d --replicas=2 --supervise k0s":          "--supervise applies to one workload, not --replicas",
		"--replicas=2 --rm k0s":                    "--rm applies to one workload, not --replicas",
		"--download a:b shell":                     "--download needs a workload, and the shell profile runs none; remove the session with sortie rm",
		"-d --rm k0s":                              "--rm requires a foreground workload",
		"-d --download a:b k0s":                    "--download requires a foreground workload",
	} {
		wantRunUsage(t, line, want)
	}
	if f, err := parseRunFlags(strings.Fields("--ttl 7d --timeout 1d12h k0s")); err != nil || f.ttl.Hours() != 168 || f.timeout.Hours() != 36 {
		t.Errorf("days: %s, %s, %v", f.ttl, f.timeout, err)
	}
	if _, err := parseRunFlags(strings.Fields("--restart=no k0s")); err != nil {
		t.Errorf("--restart=no: %v", err)
	}
	if _, _, err := ports("hunter2"); err == nil || err.Error() != "expected LOCAL:REMOTE ports in 1-65535" {
		t.Errorf("sortie port: %v", err)
	}
}

// A word after -e that is not spelled like a variable may be a value.
func TestRunEnvNameNotEchoed(t *testing.T) {
	t.Setenv("SORTIE_BACKEND", "")
	t.Setenv("hunter3", "a\nb")
	for line, want := range map[string]string{
		"-ehunter2 k0s":              "-e names a variable that is unset or empty in sortie's environment",
		"--env Hunter2 k0s":          "-e names a variable that is unset or empty in sortie's environment",
		"-e hunter3 k0s":             "-e names a variable whose value has a line break, which the env file cannot carry",
		"-e hunter-2 k0s":            "-e: not a variable name",
		"-e SORTIE_TEST_UNSET_9 k0s": "-e SORTIE_TEST_UNSET_9: SORTIE_TEST_UNSET_9 is unset or empty in sortie's environment",
	} {
		wantRunUsage(t, line, want)
	}
}

// A single launch is not called replica-1.
func TestSingleLaunchHasNoReplicaName(t *testing.T) {
	a, _, out := streamCmdFixture(t)
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("SORTIE_BACKEND", "")
	const ssh = "run --dry-run --backend ssh --host box "
	for line, want := range map[string]string{
		ssh + "bench":                     "would run ssh bench\n",
		ssh + "--name web bench":          "web\twould run ssh bench\n",
		ssh + "--replicas 1 bench":        "replica-1\twould run ssh bench\n",
		ssh + "-d --replicas 2 bench":     "replica-1\twould run ssh bench\nreplica-2\twould run ssh bench\n",
		ssh + "-d --replicas 1 -dt bench": "replica-1\twould run ssh bench\n",
	} {
		out.Reset()
		if err := a.dispatch(t.Context(), strings.Fields(line)); err != nil || out.String() != want {
			t.Errorf("%s: %q, %v, want %q", line, out, err, want)
		}
	}
	for args, want := range map[string]string{"bench": "bench", "--name web bench": "web"} {
		stdout, _, code := runJSON(t, a.Store, append([]string{"-o", "json"}, strings.Fields(ssh+args)...)...)
		var got struct{ Results []outcome }
		if err := json.Unmarshal([]byte(stdout), &got); code != 0 || err != nil || len(got.Results) != 1 || got.Results[0].Target != want {
			t.Errorf("JSON %s: exit %d, %q, %v", args, code, stdout, err)
		}
	}
	missing := "upload: " + filepath.Join(filepath.Base(dir), "gone") + ": no such file"
	if err := os.WriteFile("bad.env", []byte("hunter2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for line, want := range map[string]string{
		ssh + "--upload gone:x bench":                              missing,
		"run -d --backend ssh --host box --upload gone:x bench":    missing,
		ssh + "-d --replicas 2 --upload gone:x bench":              "replica-1: " + missing,
		ssh + "--env-file bad.env bench":                           "--env-file: line 1 is not NAME=VALUE",
		"run -d --backend ssh --host box --env-file bad.env bench": "--env-file: line 1 is not NAME=VALUE",
		ssh + "k0s": "the k0s profile needs K0S_TOKEN in its env file (an --env-file NAME=VALUE line, or -e K0S_TOKEN)",
	} {
		if err := a.dispatch(t.Context(), strings.Fields(line)); err == nil || err.Error() != want {
			t.Errorf("%s = %v, want %q", line, err, want)
		}
	}
	if all, err := a.Store.List(); err != nil || len(all) != 0 {
		t.Errorf("%d sessions, %v", len(all), err)
	}
}

func TestRunHelpLayout(t *testing.T) {
	out, _, err := tryCLI(t, "run --help")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(out, "\n") {
		if len(line) > 110 {
			t.Errorf("%d columns: %s", len(line), line)
		}
	}
	names := strings.Join(launchProfiles(), ", ")
	if !strings.Contains(strings.Join(strings.Fields(out), " "), names+"; shell opens a shell") {
		t.Errorf("run --help lacks the profile list %q", names)
	}
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"-p, --publish=LOCAL:REMOTE\n", "--provider-opt=KEY=VALUE\n", "-l, --label=KEY=VALUE\n"} {
		if !strings.Contains(out, text) || !bytes.Contains(readme, []byte(text)) {
			t.Errorf("%q missing from run --help or README.md", text)
		}
	}
	for _, c := range schemaCommands {
		for _, arg := range c.Args {
			if c.Name != "run" || !strings.HasPrefix(arg.Name, "--") {
				continue
			}
			if !strings.Contains(out, arg.Name) {
				t.Errorf("run --help lacks %s", arg.Name)
			}
			if arg.Type == "string[]" && !strings.Contains(arg.Description, "repeatable") {
				t.Errorf("schema %s does not say repeatable", arg.Name)
			}
		}
	}
}

// helpEntry returns the lines that describe option in a help text, whose entries start at a line's first "-".
func helpEntry(text, option string) string {
	var entry []string
	for line := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "-") && len(line)-len(trimmed) <= 2 {
			if len(entry) > 0 {
				break
			}
			if !strings.HasPrefix(trimmed, option) {
				continue
			}
		} else if len(entry) == 0 {
			continue
		}
		entry = append(entry, trimmed)
	}
	return strings.Join(entry, " ")
}

// A TTL removes the session, and the files on its machine, as soon as the workload ends. Help that names only
// the deadline makes users expect the files until then.
func TestTTLHelpNamesCompletion(t *testing.T) {
	out, _, err := tryCLI(t, "run --help")
	if err != nil {
		t.Fatal(err)
	}
	if entry := helpEntry(out, "--ttl="); !strings.Contains(entry, "completion") {
		t.Errorf("run --help: %q", entry)
	}
	run := schemaCommands[schemaIndex("run")]
	i := slices.IndexFunc(run.Args, func(arg schemaArg) bool { return arg.Name == "--ttl" })
	if !strings.Contains(run.Args[i].Description, "completion") {
		t.Errorf("schema: %q", run.Args[i].Description)
	}
}

// These options keep a cloud VM like --keep does. Text that names only --keep leaves VMs running unnoticed.
func TestKeepHelpNamesEveryOptionThatKeeps(t *testing.T) {
	out, _, err := tryCLI(t, "run --help")
	if err != nil {
		t.Fatal(err)
	}
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, lifetime, ok := strings.Cut(string(readme), "etached cloud workload")
	lifetime, _, _ = strings.Cut(lifetime, "\n")
	if !ok {
		t.Fatal("README.md does not say when a detached cloud workload releases its VM")
	}
	run := schemaCommands[schemaIndex("run")]
	i := slices.IndexFunc(run.Args, func(arg schemaArg) bool { return arg.Name == "--keep" })
	for _, args := range []string{"--timeout=1h", "--publish=8080:80", "--download=out:out", "-d --restart=on-failure", "-d --supervise"} {
		f, err := parseRunFlags(strings.Fields(args + " bench"))
		if err != nil {
			t.Fatal(err)
		}
		words := strings.Fields(args)
		option := words[len(words)-1]
		if !strings.HasPrefix(option, "--restart") {
			option, _, _ = strings.Cut(option, "=")
		}
		keeps := f.keep || f.managed() // runOne keeps the machine of a managed run
		for name, text := range map[string]string{"run --help": helpEntry(out, "--keep "), "schema": run.Args[i].Description, "README.md options": helpEntry(string(readme), "--keep ")} {
			if strings.Contains(text, option) != keeps {
				t.Errorf("%s keeps the VM: %v, but the %s say %q", option, keeps, name, text)
			}
		}
		if len(f.downloads) == 0 && strings.Contains(lifetime, option) != keeps { // --download needs a foreground run
			t.Errorf("%s keeps the VM: %v, but README.md says %q", option, keeps, lifetime)
		}
	}
}

func TestCompletionAfterGroupedShorts(t *testing.T) {
	a := &App{Store: session.Store{Dir: t.TempDir()}}
	for _, words := range []string{"run -dp 80:80", "run -dl a=b", "run -dp80:80", "run -dit", "run -p 80:80 -p 81:81"} {
		got, err := a.completionCandidates("benc", strings.Fields(words))
		if err != nil || !slices.Equal(got, []string{"bench"}) {
			t.Errorf("%s: %q, %v", words, got, err)
		}
	}
}
