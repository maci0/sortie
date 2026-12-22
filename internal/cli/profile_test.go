package cli

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/remote"
)

// TestScriptProfileSSH launches a custom profile on the ssh backend and drives it through wait and
// rm: arguments after PROFILE and the env file reach the script, its output lands in run.log, its exit
// status is wait's, and rm saves the log and wipes the session directory.
func TestScriptProfileSSH(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("runs launch.sh, a machine script; machines run Linux (bash 4.4+)")
	}
	f := newFixture(t)
	work := t.TempDir()
	t.Chdir(work)
	// tmux stub: runs the new session's command to completion without the host's tmux server, and
	// reports no session, so launch.sh starts the run once.
	bin := filepath.Join(work, "bin")
	tmux := "#!/bin/sh\ncase $1 in new-session) shift; while [ $# -gt 2 ]; do case $1 in -d) shift ;; -s|-x|-y) shift 2 ;; *) exit 2 ;; esac; done; exec \"$@\" ;; esac\nexit 1\n"
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(tmux), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SHELL", "/bin/true") // launch.sh ends in the login shell; end it at once
	script := filepath.Join(work, "join.sh")
	body := "#!/bin/sh\nprintf '%s|' \"$@\" \"$GREETING\" \"$D\" > out\necho profile ran\nexit 4\n"
	if err := os.WriteFile(script, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "env"), []byte("# join\nGREETING=hi there=x\nOTEL_EXPORTER_OTLP_ENDPOINT=https://example.invalid\nOTEL_RESOURCE_ATTRIBUTES=project=demo\n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.run("run", "--env-file=env", "--detach", "--backend=ssh", "--host=tester@"+f.s.Addr, "./join.sh", "a b", "c"); err != nil {
		t.Fatalf("launch: %v\n%s", err, f.err)
	}
	all, err := f.app.Store.List()
	if err != nil || len(all) != 2 || all[0].Profile != "custom" || all[0].Workdir != "" || all[0].DeployKeyID != 0 {
		t.Fatalf("sessions = %+v, err = %v", all, err)
	}
	id := all[0].ID
	d := filepath.Join(filepath.Dir(f.remoteD), id)
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(d, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	// $D is unset in the profile's env: the env file cannot shadow launch.sh's variables, and the
	// vars file is not exported.
	if !strings.Contains(read("env"), "OTEL_RESOURCE_ATTRIBUTES=project=demo,sortie.session.id="+id+",sortie.backend=ssh,sortie.profile=custom\n") {
		t.Error("missing session attributes")
	}
	if got := read("out"); got != "a b|c|hi there=x||" {
		t.Errorf("profile saw %q", got)
	}
	if got := read("exit-code"); got != "4\n" {
		t.Errorf("exit-code %q", got)
	}
	if !strings.Contains(read("run.log"), "profile ran") {
		t.Errorf("run.log %q", read("run.log"))
	}
	if st, err := os.Stat(filepath.Join(d, "env")); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("env file: %v, %v", st, err)
	}
	var code exitCode
	if err := f.run("wait", id); !errors.As(err, &code) || code != 4 {
		t.Fatalf("wait: %v", err)
	}
	if err := f.run("rm", id); err != nil || f.app.Store.Exists(id) {
		t.Fatalf("rm: %v\n%s", err, f.err)
	}
	if b, err := os.ReadFile(filepath.Join(f.app.Store.Dir, "logs", id+".log")); err != nil || !strings.Contains(string(b), "profile ran") {
		t.Errorf("saved log %q: %v", b, err)
	}
	if _, err := os.Stat(d); !os.IsNotExist(err) {
		t.Errorf("session dir not wiped: %v", err)
	}
}

func TestCheckEnvFile(t *testing.T) {
	for in, ok := range map[string]bool{
		"":                      true,
		"A=1\n# c\n\nB_2=x=y\n": true,
		"_A=\n":                 true,
		"A=1\r\n":               false,
		"A\n":                   false,
		"1A=x\n":                false,
		" A=x\n":                false,
		"A-B=x\n":               false,
		"A=x\x00\n":             false,
	} {
		_, err := parseEnvFile([]byte(in))
		if (err == nil) != ok {
			t.Errorf("parseEnvFile(%q) = %v", in, err)
		}
		if err != nil && strings.Contains(err.Error(), "x") && strings.Contains(in, "=x") {
			t.Errorf("parseEnvFile(%q) error leaks a value: %v", in, err)
		}
	}
}

// The geekbench profile uploads the bench script and runs it with --geekbench-only ahead of the
// user's arguments; without that flag the script would run the full benchmark and no Geekbench.
func TestGeekbenchProfileRunsBenchGeekbenchOnly(t *testing.T) {
	f := newFixture(t)
	work := t.TempDir()
	t.Chdir(work)
	// tmux stub: the session starts (and never runs, so nothing is downloaded) and none exists yet.
	bin := filepath.Join(work, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\n[ \"$1\" = new-session ]\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := f.run("run", "--detach", "--backend=ssh", "--host=tester@"+f.s.Addr, "geekbench", "x y"); err != nil {
		t.Fatalf("launch: %v\n%s", err, f.err)
	}
	all, err := f.app.Store.List()
	if err != nil || len(all) != 2 || all[0].Profile != "geekbench" {
		t.Fatalf("sessions = %+v, err = %v", all, err)
	}
	d := filepath.Join(filepath.Dir(f.remoteD), all[0].ID)
	if err := f.run("logs", "--follow=false", all[0].ID); err != nil {
		t.Fatalf("snapshot before the workload writes its first line: %v", err)
	}
	bench, _ := remote.ProfileScript("bench")
	if got, err := os.ReadFile(filepath.Join(d, "profile")); err != nil || !bytes.Equal(got, bench) {
		t.Errorf("uploaded profile is not the bench script (err %v)", err)
	}
	args, err := exec.Command("bash", "-c", `. "$1"; printf '%s\n' "${ARGS[@]}"`, "_", filepath.Join(d, "vars")).Output()
	if err != nil || string(args) != "--geekbench-only\nx y\n" {
		t.Errorf("ARGS = %q, %v; want --geekbench-only then the user's argument", args, err)
	}
}

// An env file saved with a BOM (Windows editor) must validate and upload the same bytes, else its
// first line reads as "\ufeffGREETING=hi" and launch.sh hands docker --env-file a key named with
// the BOM.
func TestReadProfileStripsEnvFileBOM(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "p.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := filepath.Join(dir, "env")
	if err := os.WriteFile(env, []byte("\ufeffGREETING=hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	l := &launch{flags: runFlags{profile: remote.ProfileCustom, profileFile: script, envFile: env}}
	if err := l.readProfile(); err != nil {
		t.Fatalf("readProfile: %v", err)
	}
	if got := string(l.envFile); got != "GREETING=hi\n" {
		t.Errorf("env file = %q, want the BOM stripped", got)
	}
}
