package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestRunScript runs run.sh with a stub gauntlet: flags arrive intact, sandbox and log flags are added,
// the exit status is recorded and a cloud VM is released.
func TestRunScript(t *testing.T) {
	t.Parallel()
	stub := "#!/bin/bash\nprintf '%s\\n' \"$@\" > \"$HOME/args\"\necho \"$MICROAGENT_CONFIG\" > \"$HOME/cfg\"\nexit 3\n"
	vars := Vars{
		ID: "id1", Dir: "~/.sortie/id1", Repo: "o/r", Branch: "main", Workdir: "~/work",
		GitName: "O'Brien", GitEmail: "o@example.com", Cloud: true, Release: "~/.sortie-release",
		Args: []string{"-r", "it's quoted", "--x=$(touch pwned)", "a b"},
	}
	home, d := sessionHome(t, vars, stub, nil)
	if out, err := runRunScript(t, home, d); err != nil {
		t.Fatalf("run.sh: %v\n%s", err, out)
	}
	read := func(p string) string {
		b, err := os.ReadFile(filepath.Join(home, p))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	want := strings.Join(append(vars.Args, "--sandbox-write", home+"/.cache", "--log", d+"/run.log"), "\n") + "\n"
	if got := read("args"); got != want {
		t.Errorf("gauntlet args:\n%s\nwant:\n%s", got, want)
	}
	if got := read(".sortie/id1/exit-code"); got != "3\n" {
		t.Errorf("exit-code %q", got)
	}
	if got := read("cfg"); got != d+"/microagent.toml\n" {
		t.Errorf("MICROAGENT_CONFIG %q", got)
	}
	read(".sortie-release")
	if _, err := os.Stat(filepath.Join(home, "work", "pwned")); err == nil {
		t.Error("an argument was evaluated by the shell")
	}
}

func TestRunScriptKeepAndOwnLog(t *testing.T) {
	t.Parallel()
	stub := "#!/bin/bash\nprintf '%s\\n' \"$@\" > \"$HOME/args\"\n"
	vars := Vars{ID: "id2", Dir: "~/.sortie/id2", Workdir: "~", Cloud: true, Keep: true, Release: "~/.sortie-release",
		Args: []string{"--no-sandbox", "--log=/x"}}
	home, d := sessionHome(t, vars, stub, nil)
	if out, err := runRunScript(t, home, d); err != nil {
		t.Fatalf("run.sh: %v\n%s", err, out)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "args")); string(b) != "--no-sandbox\n--log=/x\n" {
		t.Errorf("args %q: --no-sandbox and --log should suppress the added flags", b)
	}
	if _, err := os.Stat(filepath.Join(home, ".sortie-release")); err == nil {
		t.Error("released a kept VM")
	}
}

func TestRunScriptSubcommand(t *testing.T) {
	t.Parallel()
	stub := "#!/bin/bash\nprintf '%s\\n' \"$@\" > \"$HOME/args\"\n"
	vars := Vars{ID: "id3", Dir: "~/.sortie/id3", Workdir: "~", Release: "~/.sortie-release", Args: []string{"runs", "--json"}}
	home, d := sessionHome(t, vars, stub, nil)
	if out, err := runRunScript(t, home, d); err != nil {
		t.Fatalf("run.sh: %v\n%s", err, out)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "args")); string(b) != "runs\n--json\n" {
		t.Errorf("args %q: a subcommand gets no added flags", b)
	}
}

func TestPath(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"~/.sortie/x": `"$HOME"/'.sortie/x'`,
		"/workspace":  `'/workspace'`,
		"~/a'b":       `"$HOME"/'a'\''b'`,
		"~":           `"$HOME"`,
	} {
		if got := Path(in); got != want {
			t.Errorf("Path(%q) = %s, want %s", in, got, want)
		}
	}
}

// On a cloud VM, run.sh runs toolchains.sh before gauntlet and loads ~/.profile, where the installs
// put tools on PATH; a failed install is reported and gauntlet starts anyway. Off the cloud
// (ssh backend) it installs nothing on the user's server.
func TestRunScriptInstallsToolchains(t *testing.T) {
	t.Parallel()
	for _, cloud := range []bool{true, false} {
		stub := "#!/bin/bash\ncommand -v mytool > \"$HOME/found\"\nexit 0\n"
		vars := Vars{ID: "id1", Dir: "~/.sortie/id1", Repo: "o/r", Branch: "main", Workdir: "~/work",
			Cloud: cloud, Keep: true, Release: "~/.sortie-release"}
		files := map[string][]byte{
			"tools/mytool":              []byte("#!/bin/sh\n"),
			".sortie/id1/toolchains.sh": []byte("#!/bin/bash\necho \"PATH=\\\"\\$HOME/tools:\\$PATH\\\"\" >> \"$HOME/.profile\"\necho 'toolchains: go FAILED' >&2\nexit 1\n"),
		}
		home, d := sessionHome(t, vars, stub, files)
		out, err := runRunScript(t, home, d, "SHELL=/bin/true")
		if err != nil {
			t.Fatalf("cloud=%v: run.sh: %v\n%s", cloud, err, out)
		}
		found, _ := os.ReadFile(filepath.Join(home, "found"))
		ran := strings.Contains(string(out), "starting gauntlet anyway")
		if cloud != ran || cloud != strings.Contains(string(found), filepath.Join(home, "tools")) {
			t.Errorf("cloud=%v: install reported %v, gauntlet saw mytool at %q:\n%s", cloud, ran, found, out)
		}
	}
}

// Gauntlet sets GIT_SSH_COMMAND=ssh unless it is already set, which
// overrides the checkout's core.sshCommand and leaves the deploy key's sortie-github alias unresolvable,
// so every push fails. run.sh exports the checkout's command before starting gauntlet.
func TestRunScriptExportsSSHCommand(t *testing.T) {
	t.Parallel()
	stub := "#!/bin/bash\nprintf '%s' \"$GIT_SSH_COMMAND\" > \"$HOME/sshcmd\"\n"
	vars := Vars{ID: "id1", Dir: "~/.sortie/id1", Repo: "o/r", Branch: "main", Workdir: "~/work", HaveKey: true}
	home, d := sessionHome(t, vars, stub, nil)
	work := filepath.Join(home, "work")
	sshCmd := "ssh -i " + d + "/deploy_key -o HostName=github.com"
	for _, args := range [][]string{{"init", "-q", work}, {"-C", work, "config", "core.sshCommand", sshCmd}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if out, err := runRunScript(t, home, d, "SHELL=/bin/true"); err != nil {
		t.Fatalf("run.sh: %v\n%s", err, out)
	}
	if got, _ := os.ReadFile(filepath.Join(home, "sshcmd")); string(got) != sshCmd {
		t.Errorf("gauntlet saw GIT_SSH_COMMAND %q, want %q", got, sshCmd)
	}
}

// Without a UTF-8 locale gauntlet's dashboard loses its non-ASCII glyphs;
// run.sh sets C.UTF-8 under C and leaves a UTF-8 locale it was given alone.
func TestRunScriptUTF8Locale(t *testing.T) {
	t.Parallel()
	for given, want := range map[string]string{"C": "C.UTF-8", "": "C.UTF-8", "de_DE.UTF-8": "de_DE.UTF-8"} {
		stub := "#!/bin/bash\nprintf '%s' \"${LC_ALL:-$LANG}\" > \"$HOME/locale\"\n"
		vars := Vars{ID: "id1", Dir: "~/.sortie/id1", Repo: "o/r", Branch: "main", Workdir: "~/work"}
		home, d := sessionHome(t, vars, stub, nil)
		env := []string{"SHELL=/bin/true"}
		if given != "" {
			env = append(env, "LANG="+given)
		}
		if out, err := runRunScript(t, home, d, env...); err != nil {
			t.Fatalf("LANG=%q: run.sh: %v\n%s", given, err, out)
		}
		if got, _ := os.ReadFile(filepath.Join(home, "locale")); string(got) != want {
			t.Errorf("LANG=%q: gauntlet saw locale %q, want %q", given, got, want)
		}
	}
}

func TestRunScriptAgy(t *testing.T) {
	v := Vars{ID: "id1", Dir: "~/.sortie/id1", Workdir: "~/work", Agy: true, Args: []string{"review", "--agents", "agy:gemini-4-neon", "--once", "--quota-stop-pct", "85"}}
	home, d := sessionHome(t, v, `#!/bin/bash
test -z "${MICROAGENT_CONFIG+x}" && test "$(command -v agy)" = "$HOME/.sortie/id1/bin/agy" && test "$3" = agy:gemini-4-neon && test "$6" = 85
`, map[string][]byte{".sortie/id1/bin/agy": []byte("#!/bin/sh\nexit 0\n")})
	if out, err := runRunScript(t, home, d, "MICROAGENT_CONFIG=unused"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if code, err := os.ReadFile(filepath.Join(d, "exit-code")); err != nil || string(code) != "0\n" {
		t.Fatalf("exit %q: %v", code, err)
	}
}
