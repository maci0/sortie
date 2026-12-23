package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	ghURL   = "GH_RUNNER_URL=https://github.com/o/r"
	ghToken = "GH_RUNNER_TOKEN=AAATOKEN123"
)

func TestGHRunnerProfileRejectsInput(t *testing.T) {
	for name, tc := range map[string]struct {
		env  []string
		want string
	}{
		"no url":     {[]string{ghToken}, "ghrunner profile: set GH_RUNNER_URL in the env file\n"},
		"no token":   {[]string{ghURL}, "ghrunner profile: set GH_RUNNER_TOKEN in the env file\n"},
		"bad url":    {[]string{"GH_RUNNER_URL=https://evil.example/o", ghToken}, "ghrunner profile: GH_RUNNER_URL must be https://github.com/OWNER[/REPO]\n"},
		"bad token":  {[]string{ghURL, "GH_RUNNER_TOKEN=a b"}, "ghrunner profile: GH_RUNNER_TOKEN has a character outside [A-Za-z0-9_]\n"},
		"bad labels": {[]string{ghURL, ghToken, "GH_RUNNER_LABELS=a;b"}, "ghrunner profile: GH_RUNNER_LABELS has a character outside [A-Za-z0-9_.,-]\n"},
	} {
		t.Run(name, func(t *testing.T) {
			r := runProfile(t, "profile_ghrunner.sh", "", t.TempDir(), tc.env, nil)
			if r.code != 2 || r.stderr != tc.want {
				t.Fatalf("exit %d stderr %q, want 2 and %q", r.code, r.stderr, tc.want)
			}
			if strings.Contains(r.stdout+r.stderr, "AAATOKEN123") {
				t.Fatal("profile logged the token")
			}
			assertOnlySessionDir(t, r)
		})
	}
}

// ghRunnerStubs stubs sudo, runuser and podman; podman run records its argv and stdin in $HOME.
// It sits before the podman guard on PATH.
func ghRunnerStubs(t *testing.T) string {
	return bashStubDir(t, map[string]string{
		"id":      `case "$*" in "-u") echo 1000 ;; "-u sortie-runner") echo 1001 ;; *) exit 0 ;; esac` + "\n",
		"uname":   "echo 'Linux x86_64'\n",
		"crun":    "exit 0\n",
		"grep":    "exit 0\n",
		"getent":  "mkdir -p \"$HOME/rh\"\necho \"sortie-runner:x:1001:1001::$HOME/rh:/usr/sbin/nologin\"\n",
		"sudo":    "[ \"$1\" = -n ] || exit 99\nshift\n[ \"$1\" = install ] && exit 0\nexec \"$@\"\n",
		"runuser": "shift 3\nexec \"$@\"\n",
		// env -C / -i ...: keep PATH so the podman stub is found.
		"env": "while [ \"${1:0:1}\" = - ] || [[ $1 == *=* ]]; do [ \"$1\" = -C ] && shift; shift; done\nexec \"$@\"\n",
		"podman": `[ "$1" = run ] || exit 0
printf 'ARGV %s\n' "$*" >"$HOME/argv"
cat >"$HOME/stdin"
`,
	})
}

// TestGHRunnerProfileRun checks that the container gets the token on stdin only, and labels, name
// and ARGS reach config.sh.
func TestGHRunnerProfileRun(t *testing.T) {
	machineOnly(t)
	home := t.TempDir()
	r := runProfile(t, "profile_ghrunner.sh", ghRunnerStubs(t), home, []string{ghURL, ghToken, "GH_RUNNER_LABELS=gpu,big"}, []string{"--runnergroup", "ci"})
	if r.code != 0 {
		t.Fatalf("exit %d stderr %q", r.code, r.stderr)
	}
	argv, err := os.ReadFile(filepath.Join(home, "argv"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(argv), "AAATOKEN123") {
		t.Error("token on podman's argv")
	}
	for _, want := range []string{"--runtime crun", "--name sortie-sess1", "https://github.com/o/r sortie-sess1 sortie,gpu,big build-essential ", " --ephemeral --runnergroup ci\n", "linux-x64.tar.xz 8cca2e7a"} {
		if !strings.Contains(string(argv), want) {
			t.Errorf("argv %q lacks %q", argv, want)
		}
	}
	if b, err := os.ReadFile(filepath.Join(home, "stdin")); err != nil || string(b) != "AAATOKEN123\n" {
		t.Errorf("stdin %q (err %v), want the token", b, err)
	}
}

// Other users of the machine can read the arguments of processes in the container, so config.sh gets
// the token in its environment. run.sh, whose environment jobs inherit, must not have it.
func TestGHRunnerTokenOffContainerArgv(t *testing.T) {
	machineOnly(t)
	home := t.TempDir()
	stubs := ghRunnerStubs(t)
	for name, body := range map[string]string{
		// Runs the container's command here, without the profile's environment.
		"podman":    "[ \"$1\" = run ] || exit 0\nwhile [ \"$1\" != bash ]; do shift; done\nunset GH_RUNNER_TOKEN\ncd \"$HOME/ctr\" && exec \"$@\"\n",
		"sudo":      "[ \"$1\" = -n ] || exit 0\nshift\n[ \"$1\" = install ] || exec \"$@\"\n",
		"curl":      "exit 0\n",
		"rm":        "exit 0\n",
		"sha256sum": "cat >/dev/null\n",
	} {
		if err := os.WriteFile(filepath.Join(stubs, name), []byte("#!/bin/bash\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctr := filepath.Join(home, "ctr")
	if err := os.Mkdir(ctr, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"config.sh", "run.sh"} {
		body := "#!/bin/bash\nprintf '%s\\n' \"$*\" >" + name + ".argv\nexport -p >" + name + ".env\n"
		if err := os.WriteFile(filepath.Join(ctr, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r := runProfile(t, "profile_ghrunner.sh", stubs, home, []string{ghURL, ghToken}, nil)
	if r.code != 0 {
		log, _ := os.ReadFile(filepath.Join(r.d, "run.log"))
		t.Fatalf("exit %d stderr %q\n%s", r.code, r.stderr, log)
	}
	for name, want := range map[string]bool{"config.sh.argv": false, "config.sh.env": true, "run.sh.argv": false, "run.sh.env": false} {
		b, err := os.ReadFile(filepath.Join(ctr, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(b), "AAATOKEN123"); got != want {
			t.Errorf("%s holds the token = %v, want %v", name, got, want)
		}
		// The variable the runner reads --token from.
		if want && !strings.Contains(string(b), `ACTIONS_RUNNER_INPUT_TOKEN="AAATOKEN123"`) {
			t.Errorf("%s lacks ACTIONS_RUNNER_INPUT_TOKEN", name)
		}
	}
}

// GH_RUNNER_EPHEMERAL=0 drops --ephemeral from config.sh's arguments; anything but 0 or 1 is refused.
func TestGHRunnerProfileEphemeral(t *testing.T) {
	machineOnly(t)
	for _, tc := range []struct {
		value string
		want  bool
	}{{"", true}, {"1", true}, {"0", false}} {
		home := t.TempDir()
		env := []string{ghURL, ghToken}
		if tc.value != "" {
			env = append(env, "GH_RUNNER_EPHEMERAL="+tc.value)
		}
		r := runProfile(t, "profile_ghrunner.sh", ghRunnerStubs(t), home, env, nil)
		argv, err := os.ReadFile(filepath.Join(home, "argv"))
		if r.code != 0 || err != nil {
			t.Fatalf("%q: exit %d stderr %q (argv err %v)", tc.value, r.code, r.stderr, err)
		}
		if got := strings.Contains(string(argv), " --ephemeral"); got != tc.want {
			t.Errorf("%q: argv %q, want --ephemeral %v", tc.value, argv, tc.want)
		}
	}
	r := runProfile(t, "profile_ghrunner.sh", "", t.TempDir(), []string{ghURL, ghToken, "GH_RUNNER_EPHEMERAL=yes"}, nil)
	if want := "ghrunner profile: GH_RUNNER_EPHEMERAL must be 0 or 1\n"; r.code != 2 || r.stderr != want {
		t.Errorf("exit %d stderr %q, want 2 and %q", r.code, r.stderr, want)
	}
	assertOnlySessionDir(t, r)
}

// The job-started hook the profile writes deletes what a job left in the runner's home and keeps
// the entries listed at registration and _work.
func TestGHRunnerJobStartedHook(t *testing.T) {
	machineOnly(t)
	home := t.TempDir()
	if r := runProfile(t, "profile_ghrunner.sh", ghRunnerStubs(t), home, []string{ghURL, ghToken}, nil); r.code != 0 {
		t.Fatalf("exit %d stderr %q", r.code, r.stderr)
	}
	runner := t.TempDir()
	for _, p := range []string{"bin/Runner.Listener", ".runner", "_work/r/r/main.go", "_work/r/r/dist/src/a.go", "_work/r/r/.git/HEAD", "_work/_tool/go/bin", "go/pkg/mod/x", ".cache/uv/y", ".local/bin/yamllint"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(runner, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(runner, p), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(runner, ".sortie-keep"), []byte(".runner\n.sortie-keep\nbin\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Go writes its module cache read-only, and a build can leave read-only trees in the workspace.
	for _, dir := range []string{"go/pkg/mod", "_work/r/r/dist/src"} {
		if err := os.Chmod(filepath.Join(runner, dir), 0o555); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", filepath.Join(home, "rh", "job-started.sh"))
	cmd.Env = []string{"HOME=" + runner, "GITHUB_WORKSPACE=" + filepath.Join(runner, "_work", "r", "r"), "PATH=/usr/bin:/bin"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("hook: %v\n%s", err, out)
	}
	for p, want := range map[string]bool{"bin/Runner.Listener": true, ".runner": true, ".sortie-keep": true, "_work/_tool/go/bin": true, "_work/r/r": true, "_work/r/r/main.go": false, "_work/r/r/dist": false, "_work/r/r/.git": false, "go": false, ".cache": false, ".local": false} {
		if _, err := os.Stat(filepath.Join(runner, p)); (err == nil) != want {
			t.Errorf("%s exists = %v, want %v", p, err == nil, want)
		}
	}
}
