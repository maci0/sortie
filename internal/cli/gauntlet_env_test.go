package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/vm"
)

// run validates a gauntlet --env-file and each -e before any machine starts;
// install uploads the merged file mode 600 over SSH and run.sh exports it into gauntlet's
// environment verbatim, -e lines winning. No value reaches gauntlet's argv, a remote command line,
// another file on the machine, or sortie's output.
func TestGauntletEnvFile(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("runs run.sh, a machine script; machines run Linux (bash 4.4+)")
	}
	f := newFixture(t)
	work := t.TempDir()
	t.Chdir(f.local)
	git(t, f.local, "remote", "set-url", "origin", "https://github.com/o/repo.git") // prepare checks a GitHub origin; the upstream ref stays local
	write := func(name, body string, mode os.FileMode) string {
		t.Helper()
		p := filepath.Join(work, name)
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	const secret = "s3cr3t"
	bad := write("bad.env", "OTEL_EXPORTER_OTLP_HEADERS="+secret+"\nnot an assignment\n", 0o600)
	err := f.run("run", "--env-file="+bad, "--detach", "--backend=ssh", "--host=tester@"+f.s.Addr, "gauntlet")
	if err == nil || !strings.Contains(err.Error(), "line 2 is not NAME=VALUE") || strings.Contains(err.Error(), secret) {
		t.Fatalf("run with a malformed gauntlet env file: %v", err)
	}
	const eSecret = "e-s3cr3t $(touch pwned-e) 'q'"
	t.Setenv("SORTIE_TEST_E_TOKEN", eSecret)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "https://e-wins.example:4318")
	for _, e := range []string{"SORTIE_TEST_E_TOKEN=" + eSecret, "SORTIE_TEST_E_UNSET"} {
		err := f.run("run", "-e", e, "--detach", "--backend=ssh", "--host=tester@"+f.s.Addr, "gauntlet")
		if _, ok := errors.AsType[usageError](err); !ok || strings.Contains(err.Error(), "s3cr3t") {
			t.Fatalf("run -e %.20q: %v, want a usage error without the value", e, err)
		}
	}
	if conns := f.srv.Conns(); conns != 0 {
		t.Fatalf("a rejected env file reached the machine: %d connections", conns)
	}

	headers := "authorization=Bearer " + secret + " $(touch pwned) 'q' \"$HOME\""
	// No trailing newline: the -e lines must still start lines of their own.
	env := "# otel\nOTEL_EXPORTER_OTLP_ENDPOINT=https://otel.example:4318\nOTEL_EXPORTER_OTLP_HEADERS=" + headers + "\nD=/nowhere\nPATH=/usr/bin:/bin"
	stub := "#!/bin/sh\nprintf '%s\\n' \"$0\" \"$@\" > \"$HOME/gauntlet-args\"\nenv > \"$HOME/gauntlet-env\"\n"
	sum := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.Sum256(b)
		return hex.EncodeToString(h[:])
	}
	g := write("gauntlet", stub, 0o755)
	cfg := write("microagent.toml", "", 0o600)
	be, err := backend.New("ssh", map[string]string{"host": "tester@" + f.s.Addr})
	if err != nil {
		t.Fatal(err)
	}
	rf, err := parseRunFlags([]string{"--env-file=" + write("otel.env", env, 0o600), "-e", "SORTIE_TEST_E_TOKEN", "-e", "OTEL_EXPORTER_OTLP_ENDPOINT", "gauntlet", "version"})
	if err != nil {
		t.Fatal(err)
	}
	l := &launch{
		flags: rf, backend: be, microagentConfig: cfg,
		gauntlet: g, gauntletSum: sum(g), micro: g, mSum: sum(g),
	}
	if err := l.readEnvFile(); err != nil {
		t.Fatal(err)
	}
	s := *f.s
	s.ID, s.Workdir, s.Args = "1207-130000", "~", rf.gauntlet
	ctx := context.Background()
	v, err := vm.Dial(ctx, connOf(&s))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	if err := f.app.install(ctx, v, &s, l, nil); err != nil {
		t.Fatalf("install: %v\n%s", err, f.err)
	}
	var out strings.Builder
	if err := v.RunCtx(ctx, "bash "+remote.Path(sessionDirPath(&s)+"/run.sh"), nil, &out, &out); err != nil {
		t.Fatalf("run.sh: %v\n%s", err, out.String())
	}

	d := filepath.Join(f.srv.Home, ".sortie", s.ID)
	if st, err := os.Stat(filepath.Join(d, "env")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("env file on the machine: %v, %v; want mode 600", st, err)
	}
	read := func(p string) string {
		t.Helper()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("%v\nrun.sh output:\n%s", err, out.String())
		}
		return string(b)
	}
	got := read(filepath.Join(f.srv.Home, "gauntlet-env"))
	// -e OTEL_EXPORTER_OTLP_ENDPOINT follows the file's line, so its value wins.
	for _, want := range []string{"OTEL_EXPORTER_OTLP_ENDPOINT=https://e-wins.example:4318\n", "OTEL_EXPORTER_OTLP_HEADERS=" + headers + "\n", "PATH=/usr/bin:/bin\n", "SORTIE_TEST_E_TOKEN=" + eSecret + "\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("gauntlet's environment lacks %q:\n%s", want, got)
		}
	}
	if args := read(filepath.Join(f.srv.Home, "gauntlet-args")); args != filepath.Join(d, "bin", "gauntlet")+"\nversion\n" {
		t.Errorf("gauntlet argv %q; want $D/bin/gauntlet version (an env key D or PATH must not change what runs)", args)
	}
	for _, p := range []string{"pwned", "pwned-e"} {
		if _, err := os.Stat(filepath.Join(f.srv.Home, p)); !os.IsNotExist(err) {
			t.Errorf("an env value was run as shell code (%s exists)", p)
		}
	}
	for _, c := range f.srv.Commands() {
		if strings.Contains(c, secret) || strings.Contains(c, "otel.example") {
			t.Errorf("remote command carries an env value: %q", c)
		}
	}
	// secret is a substring of eSecret, so these checks cover both.
	for name, text := range map[string]string{"stdout": f.out.String(), "stderr": f.err.String(), "run.sh output": out.String()} {
		if strings.Contains(text, secret) {
			t.Errorf("%s carries an env value: %q", name, text)
		}
	}
	// On the machine, only the env file holds a value.
	if err := filepath.WalkDir(d, func(p string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() || p == filepath.Join(d, "env") {
			return err
		}
		if b, err := os.ReadFile(p); err != nil || strings.Contains(string(b), secret) || strings.Contains(string(b), "e-wins") {
			t.Errorf("%s holds an env value (read error %v)", p, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestGauntletAgyInstall(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux worker")
	}
	f := newFixture(t)
	be, err := backend.New("ssh", map[string]string{"host": "tester@" + f.s.Addr})
	if err != nil {
		t.Fatal(err)
	}
	rf, err := parseRunFlags([]string{"--gauntlet-agent=agy", "gauntlet", "review"})
	if err != nil {
		t.Fatal(err)
	}
	s := *f.s
	s.ID, s.Workdir, s.Args = "1207-130000", "~", rf.gauntlet
	stub := []byte("#!/bin/sh\necho --quota-stop-pct fail closed >&2\n")
	sum := sha256.Sum256(stub)
	l := &launch{flags: rf, backend: be, gauntlet: filepath.Join(t.TempDir(), "gauntlet"), gauntletSum: hex.EncodeToString(sum[:])}
	if err := os.WriteFile(l.gauntlet, stub, 0o755); err != nil {
		t.Fatal(err)
	}
	v, err := vm.Dial(t.Context(), connOf(&s))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	if err := f.app.install(t.Context(), v, &s, l, nil); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.srv.Home, ".sortie", s.ID)
	for _, name := range []string{"microagent.toml", "bin/microagent", "env"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("unexpected %s: %v", name, err)
		}
	}
	// A signed-in worker needs no interactive exchange. Probe output must stay private.
	if err := os.WriteFile(filepath.Join(dir, "bin", "agy"), []byte(`#!/bin/sh
case "$*" in
  "login --help") echo --status --no-browser >&2 ;;
  "usage --help") echo --json >&2 ;;
  "login --status") echo private-status >&2 ;;
  *) exit 1 ;;
esac
`), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := f.app.loginAgy(t.Context(), v, &s); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.err.String()+f.out.String(), "private-status") {
		t.Fatal("login status reached launch output")
	}
}
