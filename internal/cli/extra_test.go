package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func TestParseRunFlagsEdges(t *testing.T) {
	t.Setenv("SORTIE_BACKEND", "")
	f, err := parseRunFlags([]string{"--host", "me@box", "--backend=ssh", "gauntlet"})
	if err != nil || f.host != "me@box" || f.backend != "ssh" {
		t.Errorf("space-valued flags: %+v, %v", f, err)
	}
	f, err = parseRunFlags([]string{"--help"})
	if err != nil || !f.help {
		t.Errorf("--help: %+v, %v", f, err)
	}
	// Empty/blank --backend= and --host= are usage errors, as are missing values;
	// TestParseRunFlags also pins --backend=.
	for _, bad := range [][]string{
		{"--host"},               // missing value at end
		{"--keep=x", "gauntlet"}, // boolean with value
		{"--backend="},           // blank value is an error, never the default; only an empty env value is unset
		{"--host="},              // blank value is an error, never falls back to the default
		{"--host=box", "--backend=agy", "gauntlet"},
	} {
		if _, err := parseRunFlags(bad); err == nil {
			t.Errorf("parseRunFlags(%q) succeeded", bad)
		}
	}
}

func TestDoctorRejectsGauntletFlagsAndUnknownBackend(t *testing.T) {
	app := &App{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
	if err := app.doctor(context.Background(), []string{"-j", "2"}); err == nil || !strings.Contains(err.Error(), "unknown flag -j (see sortie doctor --help)") {
		t.Errorf("doctor with gauntlet flag = %v", err)
	}
	if err := app.doctor(context.Background(), []string{"--bogus"}); err == nil {
		t.Error("doctor with unknown flag succeeded")
	}
}

func TestDoctorReportsFailuresWithoutRepo(t *testing.T) {
	noGhStub(t)
	t.Setenv("SORTIE_BACKEND", "")
	// no key, no microagent config, no token, outside a repo (warn only): doctor must exit 1 via exitCode
	dir := t.TempDir()
	prev, _ := os.Getwd()
	defer func() { _ = os.Chdir(prev) }()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	out := &bytes.Buffer{}
	app := &App{Out: out, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
	err := app.doctor(context.Background(), []string{"--backend=nosuch"})
	if kind, code := errorKindOf(err); kind != kindCheckFailed || code != 1 {
		t.Errorf("doctor err = %v (%s, exit %d), want check_failed exit 1; out:\n%s", err, kind, code, out.String())
	}
	for _, want := range []string{"FAIL", "backend:"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("doctor output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestReplaceFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	dst := filepath.Join(dir, "dst")
	if err := os.WriteFile(src, []byte("new-binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if kept, err := replaceFileAt(t.Context(), src, dst, time.Time{}); err != nil || !kept {
		t.Fatalf("replaceFile = kept %v, err %v; want kept=true, err=nil", kept, err)
	}
	b, err := os.ReadFile(dst)
	if err != nil || string(b) != "new-binary" {
		t.Errorf("replaced dst = %q, %v", b, err)
	}
	fi, _ := os.Stat(dst)
	if fi.Mode().Perm() != 0o755 {
		t.Errorf("replaced mode = %o, want 755", fi.Mode().Perm())
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".sortie-update-") {
			t.Errorf("temp update file left behind: %s", e.Name())
		}
	}
	if _, err := replaceFileAt(t.Context(), filepath.Join(dir, "missing"), dst, time.Time{}); err == nil {
		t.Error("replaceFile from a missing source succeeded")
	}
	if b, _ := os.ReadFile(dst); string(b) != "new-binary" {
		t.Errorf("failed replace clobbered dst: %q", b)
	}
}

func TestBackendForAndDirs(t *testing.T) {
	s := &session.Session{ID: "1207-150000", Backend: "ssh", Transport: session.TransportSSH, Addr: "box:2222", User: "me"}
	b, err := backendFor(s)
	if err != nil {
		t.Fatal(err)
	}
	if b.Cloud() {
		t.Error("ssh backendFor reports cloud")
	}
	// recorded empty user -> host without @ still parses
	s2 := &session.Session{ID: "1207-150000", Backend: "ssh", Transport: session.TransportSSH, Addr: "box:22"}
	if _, err := backendFor(s2); err != nil {
		t.Errorf("backendFor ssh without user: %v", err)
	}
	// unknown recorded backend is an error, never a silent fallback
	if _, err := backendFor(&session.Session{Backend: "nosuch"}); err == nil {
		t.Error("backendFor unknown backend succeeded")
	}
	if got := sessionDirPath(s); got != "~/.sortie/1207-150000" {
		t.Errorf("sessionDirPath = %q", got)
	}
	if got := tmuxTarget(s); got != "'=sortie-1207-150000'" {
		t.Errorf("tmuxTarget = %q", got)
	}
}

func TestDispatchVersionHelpAndListEmpty(t *testing.T) {
	out, errb := &bytes.Buffer{}, &bytes.Buffer{}
	app := &App{Version: "v1.2.3", Out: out, Err: errb, Store: session.Store{Dir: filepath.Join(t.TempDir(), "none")}}
	if err := app.dispatch(context.Background(), []string{"version"}); err != nil || out.String() != "sortie v1.2.3\n" {
		t.Errorf("version = %v, %q", err, out.String())
	}
	out.Reset()
	if err := app.dispatch(context.Background(), []string{"--help"}); err != nil || !strings.Contains(out.String(), "sortie update") {
		t.Errorf("help = %v, %q", err, out.String())
	}
	out.Reset()
	errb.Reset()
	if err := app.dispatch(context.Background(), []string{"ls"}); err != nil || out.Len() != 0 || errb.String() != "no sessions\n" {
		t.Errorf("ls empty = %v err=%q out=%q", err, errb.String(), out.String())
	}
	// withSession rejects two IDs
	st := session.Store{Dir: t.TempDir()}
	if err := st.Save(&session.Session{ID: "1207-150000", Backend: "ssh", Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
	app2 := &App{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: st}
	if err := app2.dispatch(context.Background(), []string{"status", "a", "b"}); err == nil || !strings.Contains(err.Error(), "at most one") {
		t.Errorf("status with two IDs = %v", err)
	}
}

func TestCacheDirAndMicroagentConfig(t *testing.T) {
	t.Setenv("MICROAGENT_CONFIG", "/somewhere/custom.toml")
	if got, _ := microagentConfig(); got != "/somewhere/custom.toml" {
		t.Errorf("microagentConfig env = %q", got)
	}
	t.Setenv("MICROAGENT_CONFIG", "")
	if got, _ := microagentConfig(); !strings.HasSuffix(got, filepath.Join(".microagent", "config.toml")) {
		t.Errorf("microagentConfig default = %q", got)
	}
	// Path env: ASCII trim only (like SORTIE_SSH_KEY). A leading NBSP is a
	// path character: trimming it would silently point at another file.
	t.Setenv("MICROAGENT_CONFIG", "\u00a0/somewhere/custom.toml")
	if got, _ := microagentConfig(); got != "\u00a0/somewhere/custom.toml" {
		t.Errorf("microagentConfig NBSP-led = %q, want the NBSP kept", got)
	}
	t.Setenv("MICROAGENT_CONFIG", "  /somewhere/custom.toml ")
	if got, _ := microagentConfig(); got != "/somewhere/custom.toml" {
		t.Errorf("microagentConfig ASCII-padded = %q, want trimmed", got)
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	d, err := cacheDir()
	if err != nil || !strings.HasSuffix(d, "sortie") {
		t.Errorf("cacheDir = %q, %v", d, err)
	}
}

func TestWipeCmdCloudVsLocal(t *testing.T) {
	s := &session.Session{ID: "1207-150000"}
	local := wipeCmd(s, false)
	// qSessionDir renders the session dir as remote.Path does ("$HOME"/'.sortie/1207-150000'),
	// never a bare ~/.sortie/... (some shells do not expand ~ mid-word).
	if strings.Contains(local, ".vm-release") || !strings.Contains(local, `"$HOME"/'.sortie/1207-150000'`) {
		t.Errorf("local wipe = %q", local)
	}
	cloud := wipeCmd(s, true)
	if !strings.Contains(cloud, `touch "$HOME"/'.vm-release' && { sync "$HOME"/'.vm-release' "$HOME" 2>/dev/null || sync; }`) {
		t.Errorf("cloud wipe = %q", cloud)
	}
}

// doctor checks what run needs for the chosen profile: only gauntlet needs
// the GitHub token, microagent config and git identity, and it fails
// outside a clean repo as run does.
func TestDoctorFollowsProfile(t *testing.T) {
	noGhStub(t)
	t.Setenv("SORTIE_EXPERIMENTAL_AGY", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Chdir(t.TempDir())
	doctor := func(args ...string) string {
		out := &bytes.Buffer{}
		app := &App{Out: out, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
		_ = app.doctor(context.Background(), args)
		return out.String()
	}
	out := doctor("--backend=agy", "--profile=shell")
	for _, gauntletOnly := range []string{"GitHub token", "microagent config", "pushed GitHub repo"} {
		if strings.Contains(out, gauntletOnly) {
			t.Errorf("doctor --profile=shell checks %q, which only gauntlet needs:\n%s", gauntletOnly, out)
		}
	}
	if out := doctor("--backend=agy"); !strings.Contains(out, "FAIL  current dir is a clean, pushed GitHub repo") {
		t.Errorf("doctor for gauntlet outside a repo does not fail the repo check:\n%s", out)
	}
}

// rm's wipe stops the profile itself, not only its tmux session: a Nomad
// agent takes tmux's SIGHUP as "reload config" and keeps running, and a
// container started with --image outlives its docker client.
func TestWipeCmdStopsProfileAndContainer(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the wipe checks the profile's /proc cmdline; machines are Linux")
	}
	home := t.TempDir()
	s := &session.Session{ID: "1207-150000", Image: "ghcr.io/o/img:1"}
	d := filepath.Join(home, ".sortie", s.ID)
	bin := filepath.Join(home, "bin")
	for _, p := range []string{d, bin} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	docker := "#!/bin/sh\necho \"$*\" >> \"$HOME/docker-args\"\n[ \"$1\" = ps ] && echo c1\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(docker), 0o755); err != nil {
		t.Fatal(err)
	}
	sleepBin, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	// Started by its $D/profile path, as launch.sh execs it.
	if err := os.Symlink(sleepBin, filepath.Join(d, "profile")); err != nil {
		t.Fatal(err)
	}
	done := startPIDFile(t, d, exec.Command(filepath.Join(d, "profile"), "30"))
	wipe := exec.Command("sh", "-c", wipeCmd(s, false))
	wipe.Env = []string{"HOME=" + home, "PATH=" + bin + ":/usr/bin:/bin", "TMUX_TMPDIR=" + home}
	if out, err := wipe.CombinedOutput(); err != nil {
		t.Fatalf("wipe: %v\n%s", err, out)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("wipe left the profile process running")
	}
	if b, _ := os.ReadFile(filepath.Join(home, "docker-args")); !strings.Contains(string(b), "\nstop c1\n") {
		t.Errorf("docker calls = %q, want the sortie-%s container stopped", b, s.ID)
	}
	if _, err := os.Stat(d); err == nil {
		t.Error("wipe left the session directory")
	}
}

// A stale profile.pid (the machine rebooted, or launch.sh died before
// writing exit-code) can name an unrelated process by now: the wipe must
// not signal it.
func TestWipeCmdSparesStalePID(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the wipe checks the profile's /proc cmdline; machines are Linux")
	}
	home := t.TempDir()
	s := &session.Session{ID: "1207-150000"}
	d := filepath.Join(home, ".sortie", s.ID)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	done := startPIDFile(t, d, exec.Command("sleep", "30"))
	wipe := exec.Command("sh", "-c", wipeCmd(s, false))
	wipe.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "TMUX_TMPDIR=" + home}
	if out, err := wipe.CombinedOutput(); err != nil {
		t.Fatalf("wipe: %v\n%s", err, out)
	}
	select {
	case err := <-done:
		t.Fatalf("wipe signalled an unrelated process named by a stale profile.pid: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
}

// startPIDFile starts cmd and records its PID in d/profile.pid, as launch.sh does; the returned
// channel yields cmd's exit.
func startPIDFile(t *testing.T, d string, cmd *exec.Cmd) <-chan error {
	t.Helper()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	if err := os.WriteFile(filepath.Join(d, "profile.pid"), []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return done
}
