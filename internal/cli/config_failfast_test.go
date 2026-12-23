package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
)

// run() names a typo'd SORTIE_BACKEND before the terminal check: a non-detached
// launch in a non-terminal reports the backend, not "attaching needs a terminal".
func TestRunRejectsUnknownBackendBeforeTerminalCheck(t *testing.T) {
	t.Setenv("SORTIE_BACKEND", "bogus")
	app := &App{Out: os.Stdout, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
	err := app.run(context.Background(), []string{"gauntlet"})
	if err == nil || !strings.Contains(err.Error(), "unknown backend") || !strings.Contains(err.Error(), `"bogus"`) {
		t.Errorf("run with bogus SORTIE_BACKEND = %v, want unknown-backend naming the value", err)
	}
	if _, ok := errors.AsType[usageError](err); !ok {
		t.Errorf("run bogus backend err = %T, want usageError (exit 2)", err)
	}
}

// With no home, a default microagent config would anchor under the temp
// dir: a file planted there passes doctor while a launch (HOME restored)
// uploads the real config, split-brain secrets. No home and no explicit
// MICROAGENT_CONFIG refuses; an explicit absolute path needs no home.
func TestMicroagentConfigNoHome(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("MICROAGENT_CONFIG", "")
	if _, herr := textbound.HomeDir(); herr != nil {
		if _, err := microagentConfig(); err == nil || !strings.Contains(err.Error(), "no home directory") {
			t.Errorf("microagentConfig(no home) = %v, want no-home refusal", err)
		}
		cfg := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(cfg, []byte("# cfg\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("MICROAGENT_CONFIG", cfg)
		if _, err := microagentConfig(); err != nil {
			t.Errorf("microagentConfig(no home, explicit) = %v, want nil", err)
		}
	}
}

// MICROAGENT_CONFIG naming a directory passes Stat but fails at install, after
// provisioning; prepare must refuse it, in doctor's words.
func TestMicroagentConfigMustBeRegularFile(t *testing.T) {
	dir := t.TempDir()
	if err := checkMicroagentConfig(dir); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("checkMicroagentConfig(dir) = %v, want not-a-regular-file refusal", err)
	}
	cfg := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(cfg, []byte("# cfg\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkMicroagentConfig(cfg); err != nil {
		t.Errorf("checkMicroagentConfig(file) = %v, want nil", err)
	}
	if err := checkMicroagentConfig(filepath.Join(dir, "missing.toml")); err == nil || !strings.Contains(err.Error(), "microagent config at") {
		t.Errorf("checkMicroagentConfig(missing) = %v, want missing-config error", err)
	}
	if err := checkMicroagentConfig("relative/config.toml"); err == nil || !strings.Contains(err.Error(), "relative") {
		t.Errorf("checkMicroagentConfig(relative) = %v, want relative refusal", err)
	}
	// An unreadable regular file passes Stat but fails at install: it must
	// fail here too. Root ignores mode bits, so pin this only where the
	// open refuses.
	if err := os.Chmod(cfg, 0o000); err != nil {
		t.Fatal(err)
	}
	if f, oerr := os.Open(cfg); oerr == nil {
		_ = f.Close()
	} else if err := checkMicroagentConfig(cfg); err == nil || !strings.Contains(err.Error(), "microagent config at") {
		t.Errorf("checkMicroagentConfig(unreadable) = %v, want unreadable refusal", err)
	}
	if err := os.Chmod(cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	// Stat/Open follow a symlinked config but install's no-follow upload
	// refuses it after provisioning; the check must predict install exactly.
	link := filepath.Join(dir, "link.toml")
	if err := os.Symlink(cfg, link); err != nil {
		t.Skip(err)
	}
	if err := checkMicroagentConfig(link); err == nil || !strings.Contains(err.Error(), "microagent config at") {
		t.Errorf("checkMicroagentConfig(symlink) = %v, want refusal", err)
	}
}

// doctor "check[s] local prerequisites ... without starting anything": a
// relative XDG_CACHE_HOME fails every launch and update at cacheDir(), so
// doctor must FAIL that line, not pass silently.
func TestDoctorReportsCacheDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GH_TOKEN", "unused")
	out := &bytes.Buffer{}
	app := &App{Out: out, Err: &bytes.Buffer{}, Store: session.Store{Dir: filepath.Join(home, "state")}}

	t.Setenv("XDG_CACHE_HOME", "relative/cache")
	_ = app.doctor(context.Background(), nil)
	if !strings.Contains(out.String(), "FAIL  release cache dir") || !strings.Contains(out.String(), "relative") {
		t.Errorf("doctor with relative XDG_CACHE_HOME lacks cache FAIL line:\n%s", out)
	}

	out.Reset()
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	_ = app.doctor(context.Background(), nil)
	if !strings.Contains(out.String(), "ok    release cache dir") {
		t.Errorf("doctor with absolute XDG_CACHE_HOME lacks cache ok line:\n%s", out)
	}
}

// A relative XDG_STATE_HOME must not silently send sessions to the home
// fallback store: store-backed commands from a default-env App refuse at
// dispatch, help/version stay usable, and doctor reports a FAIL line
// instead of refusing.
func TestStateDirRelativeFailsDispatchAndDoctorReports(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GH_TOKEN", "unused")
	t.Setenv("XDG_STATE_HOME", "relstate")
	out := &bytes.Buffer{}
	app := &App{Out: out, Err: &bytes.Buffer{}, Store: session.DefaultStore(), storeFromEnv: true}

	if err := app.dispatch(context.Background(), []string{"ls"}); err == nil || !strings.Contains(err.Error(), "XDG_STATE_HOME") {
		t.Errorf("dispatch ls with relative XDG_STATE_HOME = %v, want refusal", err)
	}
	if err := app.dispatch(context.Background(), []string{"--help"}); err != nil {
		t.Errorf("dispatch --help with relative XDG_STATE_HOME = %v, want nil", err)
	}
	// The launch path's help and usage errors need no store: --help shows
	// help, and a run usage error (a value on a boolean flag) reports
	// exit-2 wording, not the state refusal. A valid launch still refuses
	// at the state gate (run checks it after parseRunFlags/backend
	// validation).
	if err := app.dispatch(context.Background(), []string{"--help"}); err != nil {
		t.Errorf("dispatch --help with relative XDG_STATE_HOME = %v, want nil", err)
	}
	if err := app.dispatch(context.Background(), []string{"run", "--backend=ssh", "--help"}); err != nil {
		t.Errorf("dispatch --backend=ssh --help with relative XDG_STATE_HOME = %v, want nil", err)
	}
	if err := app.dispatch(context.Background(), []string{"run", "--detach=x", "shell"}); err == nil || !strings.Contains(err.Error(), "--detach expects true or false") || strings.Contains(err.Error(), "XDG_STATE_HOME") {
		t.Errorf("dispatch run --detach=x with relative XDG_STATE_HOME = %v, want usage error", err)
	}
	if err := app.dispatch(context.Background(), []string{"run", "--backend=bogus", "shell"}); err == nil || !strings.Contains(err.Error(), "unknown backend") || strings.Contains(err.Error(), "XDG_STATE_HOME") {
		t.Errorf("dispatch --backend=bogus with relative XDG_STATE_HOME = %v, want unknown-backend usage error", err)
	}
	if err := app.dispatch(context.Background(), []string{"run", "--backend=ssh", "--host=localhost", "--detach", "shell"}); err == nil || !strings.Contains(err.Error(), "XDG_STATE_HOME") {
		t.Errorf("dispatch valid launch with relative XDG_STATE_HOME = %v, want state refusal", err)
	}
	// update reads no session state (only the cache dir, checked inside
	// update), so a relative XDG_STATE_HOME must not block it: dispatch
	// reaches update's own error (no token/network here); an error naming
	// XDG_STATE_HOME is the state refusal leaking through.
	if err := app.dispatch(context.Background(), []string{"update", "--check"}); err != nil && strings.Contains(err.Error(), "XDG_STATE_HOME") {
		t.Errorf("dispatch update with relative XDG_STATE_HOME = %v, want no state refusal", err)
	}
	out.Reset()
	_ = app.doctor(context.Background(), nil)
	if !strings.Contains(out.String(), "FAIL  session state dir") || !strings.Contains(out.String(), "relative") {
		t.Errorf("doctor with relative XDG_STATE_HOME lacks state FAIL line:\n%s", out)
	}
}

// A help token that is data, such as a remote command's -h, prints no help, so the command must not
// reach the home fallback store.
func TestStateDirGateSeesOnlyOwnHelp(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", "relstate")
	app := &App{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.DefaultStore(), storeFromEnv: true}
	for _, args := range [][]string{
		{"exec", "1207-150000", "df", "-h"},
		{"exec", "-it", "1207-150000", "df", "-h"},
		{"ssh", "worker", "df", "--help"},
		{"batch", "-l", "a=1", "exec", "df", "-h"},
		{"inspect", "--format", "-h", "worker"},
		{"ps", "-qf", "-h"},
	} {
		if err := app.dispatch(t.Context(), args); err == nil || !strings.Contains(err.Error(), "XDG_STATE_HOME") {
			t.Errorf("%q with a relative XDG_STATE_HOME = %v, want refusal", args, err)
		}
	}
	for _, args := range [][]string{
		{"exec", "-t", "-h"},
		{"batch", "-l", "a=1", "--help"},
		{"history", "--since", "1h", "-h"},
		{"ps", "-q", "-h"},
		{"rm", "worker", "-h"},
	} {
		if err := app.dispatch(t.Context(), args); err != nil {
			t.Errorf("%q with a relative XDG_STATE_HOME = %v, want help", args, err)
		}
	}
}

// doctor reads SORTIE_NOMAD_MODE as a launch does, ignoring case and surrounding spaces.
func TestDoctorNomadMode(t *testing.T) {
	home := t.TempDir()
	for name, value := range map[string]string{
		"HOME": home, "XDG_CONFIG_HOME": home, "XDG_CACHE_HOME": home, "GH_TOKEN": "unused", "SORTIE_HOST": "",
		"PATH": home, "NOMAD_SERVERS": "192.0.2.1:4647",
	} {
		t.Setenv(name, value)
	}
	for _, mode := range []string{"external", " External "} {
		t.Setenv("SORTIE_NOMAD_MODE", mode)
		if _, err := nomadIP("192.0.2.1:4647"); err != nil {
			t.Fatalf("a launch refuses mode %q: %v", mode, err)
		}
		out := &bytes.Buffer{}
		app := &App{Out: out, Err: &bytes.Buffer{}, Store: session.Store{Dir: filepath.Join(home, "state")}}
		_ = app.doctor(t.Context(), []string{"--all", "--backend=provider", "--provider=x", "--profile=shell"})
		if !strings.Contains(out.String(), "ok    External Nomad worker configuration") || strings.Contains(out.String(), "Managed Nomad") {
			t.Errorf("doctor with SORTIE_NOMAD_MODE=%q:\n%s", mode, out)
		}
	}
}

// A relative SORTIE_SSH_KEY resolves against the cwd, so the same command reads
// a different key per directory: doctor FAILs the key line with the relative
// refusal for cloud and ssh backends.
func TestDoctorReportsRelativeSSHKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GH_TOKEN", "unused")
	t.Setenv("SORTIE_SSH_KEY", "relkey")
	out := &bytes.Buffer{}
	app := &App{Out: out, Err: &bytes.Buffer{}, Store: session.Store{Dir: filepath.Join(home, "state")}}
	_ = app.doctor(context.Background(), []string{"--backend=ssh", "--host=localhost"})
	if !strings.Contains(out.String(), "FAIL  SSH key") || !strings.Contains(out.String(), "SORTIE_SSH_KEY is relative") {
		t.Errorf("doctor with relative SORTIE_SSH_KEY lacks key FAIL line:\n%s", out)
	}
}

// A relative SSH_AUTH_SOCK dials cwd-relative, unlike every sibling path
// env: doctor FAILs the key line for the ssh backend; cloud backends
// ignore the agent socket.
func TestDoctorReportsRelativeAgentSock(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GH_TOKEN", "unused")
	t.Setenv("SSH_AUTH_SOCK", "rel.sock")
	out := &bytes.Buffer{}
	app := &App{Out: out, Err: &bytes.Buffer{}, Store: session.Store{Dir: filepath.Join(home, "state")}}
	_ = app.doctor(context.Background(), []string{"--backend=ssh", "--host=localhost"})
	if !strings.Contains(out.String(), "FAIL  SSH key") || !strings.Contains(out.String(), "SSH_AUTH_SOCK is relative") {
		t.Errorf("doctor ssh with relative SSH_AUTH_SOCK lacks key FAIL line:\n%s", out)
	}
	out.Reset()
	_ = app.doctor(context.Background(), []string{"--backend=grok"})
	if strings.Contains(out.String(), "SSH_AUTH_SOCK is relative") {
		t.Errorf("doctor grok must ignore SSH_AUTH_SOCK:\n%s", out)
	}
}
