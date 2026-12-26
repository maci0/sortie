package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/agent"
	"github.com/maci0/sortie/internal/session"
)

func TestReplaceFileVerifiedAtRejectsTamperedAndSymlinkSrc(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("self-update is unsupported on Windows")
	}
	dir := t.TempDir()
	dst := filepath.Join(dir, "sortie")
	if err := os.WriteFile(dst, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "cached-binary")
	if err := os.WriteFile(src, []byte("tampered-binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantSum := sha256.Sum256([]byte("expected-binary"))
	if _, err := replaceFileVerifiedAt(t.Context(), src, dst, hex.EncodeToString(wantSum[:]), time.Time{}); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("tampered src: err = %v, want checksum mismatch", err)
	}
	if b, err := os.ReadFile(dst); err != nil || string(b) != "old-binary" {
		t.Fatalf("dst after tampered src = %q, %v; want old-binary", b, err)
	}
	if _, err := os.Lstat(dst + ".prev"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".prev after tampered src: err = %v, want ErrNotExist", err)
	}

	linkSrc := filepath.Join(dir, "cached-link")
	if err := os.Symlink(src, linkSrc); err != nil {
		t.Fatal(err)
	}
	gotSum := sha256.Sum256([]byte("tampered-binary"))
	if _, err := replaceFileVerifiedAt(t.Context(), linkSrc, dst, hex.EncodeToString(gotSum[:]), time.Time{}); err == nil {
		t.Fatal("symlinked src succeeded, want refusal")
	}
	if b, err := os.ReadFile(dst); err != nil || string(b) != "old-binary" {
		t.Fatalf("dst after symlinked src = %q, %v; want old-binary", b, err)
	}

	if err := os.WriteFile(src, []byte("expected-binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	kept, err := replaceFileVerifiedAt(t.Context(), src, dst, hex.EncodeToString(wantSum[:]), time.Time{})
	if err != nil || !kept {
		t.Fatalf("valid verified src: kept=%v err=%v", kept, err)
	}
	if b, err := os.ReadFile(dst); err != nil || string(b) != "expected-binary" {
		t.Fatalf("dst = %q, %v; want expected-binary", b, err)
	}
	if b, err := os.ReadFile(dst + ".prev"); err != nil || string(b) != "old-binary" {
		t.Fatalf(".prev = %q, %v; want old-binary", b, err)
	}
}

func TestLaunchErrorRedactsEnvSecretContainingCredentialPattern(t *testing.T) {
	t.Parallel()
	urlSecret := "https://alice:hunter2@internal.example/my-secret-path"
	authSecret := "prefix Bearer tok123456 my-secret-suffix"
	l := &launch{
		envFile: []byte("API_URL=" + urlSecret + "\nAUTH=" + authSecret + "\n"),
	}
	raw := errors.New("boom: url=" + urlSecret + " header=" + authSecret + " extra=ghp_1234567890abcdef")
	got := launchError(raw, &session.Session{}, l).Error()
	for _, leak := range []string{"hunter2", "internal.example", "my-secret-path", "tok123456", "my-secret-suffix", "ghp_1234567890abcdef"} {
		if strings.Contains(got, leak) {
			t.Errorf("launchError leaked %q in %q", leak, got)
		}
	}
}

func TestHealthSetAgentStateValidatesGuestPayload(t *testing.T) {
	t.Parallel()
	intPtr := func(n int) *int { return &n }

	bad := []agent.HealthResult{
		{Status: "\x1b[31mready", Check: "process"},
		{Status: "ready", Check: "process\nforged"},
		{Status: "ready", Check: "exit-code"},
		{Status: "ready", Check: "process", ExitCode: intPtr(0)},
		{Status: "succeeded", Check: "exit-code", ExitCode: intPtr(1)},
		{Status: "failed", Check: "exit-code", ExitCode: intPtr(0)},
		{Status: "failed", Check: "exit-code", ExitCode: intPtr(-1)},
		{Status: "failed", Check: "exit-code", ExitCode: intPtr(256)},
		{Status: "succeeded", Check: "exit-code", ExitCode: nil},
	}
	for _, tc := range bad {
		r := healthResult{ID: "20261212-120000", Profile: "bench", Status: "unknown", Check: "workload"}
		r.setAgentState(tc)
		if r.Status != "unknown" || r.Check != "workload" || r.ExitCode != nil {
			t.Errorf("setAgentState(%+v) accepted untrusted result: %+v", tc, r)
		}
	}

	r := healthResult{ID: "20261212-120000", Profile: "bench", Status: "unknown", Check: "workload"}
	r.setAgentState(agent.HealthResult{Status: "ready", Check: "process"})
	if r.Status != "ready" || r.Check != "process" || r.ExitCode != nil {
		t.Errorf("valid ready pair = %+v", r)
	}

	r = healthResult{ID: "20261212-120000", Profile: "bench", Status: "unknown", Check: "workload"}
	r.setAgentState(agent.HealthResult{Status: "succeeded", Check: "exit-code", ExitCode: intPtr(0)})
	if r.Status != "succeeded" || r.Check != "exit-code" || r.ExitCode == nil || *r.ExitCode != 0 {
		t.Errorf("valid exit 0 = %+v", r)
	}

	r = healthResult{ID: "20261212-120000", Profile: "bench", Status: "unknown", Check: "workload"}
	r.setAgentState(agent.HealthResult{Status: "failed", Check: "exit-code", ExitCode: intPtr(7)})
	if r.Status != "failed" || r.Check != "exit-code" || r.ExitCode == nil || *r.ExitCode != 7 {
		t.Errorf("valid exit 7 = %+v", r)
	}
}

func TestHealthCommandGHRunnerMatcherLiteralDot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses awk")
	}
	if !strings.Contains(healthCommand, "ghrunner) want='^Runner[.]Listener$' ;;") {
		t.Fatalf("healthCommand should escape the dot in Runner.Listener")
	}
	out, err := exec.CommandContext(t.Context(), "awk", `BEGIN { print ("Runner.Listener" ~ "^Runner[.]Listener$"), ("RunnerXListener" ~ "^Runner[.]Listener$") }`).Output()
	if err != nil {
		t.Skipf("awk unavailable: %v", err)
	}
	if strings.TrimSpace(string(out)) != "1 0" {
		t.Fatalf("awk match = %q, want %q", strings.TrimSpace(string(out)), "1 0")
	}
}

func TestScheduleTTLWithoutContextDeadline(t *testing.T) {
	if !monitorSupported {
		t.Skip("detached supervision requires Unix")
	}
	oldExe := monitorExe
	t.Cleanup(func() { monitorExe = oldExe })
	monitorExe = func() (string, error) { return exec.LookPath("true") }

	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	store := session.Store{Dir: t.TempDir()}
	a := &App{Store: store, Now: func() time.Time { return now }}
	s := &session.Session{ID: "20261212-120000", Created: now, Profile: "bench", Keep: true}
	if err := a.schedule(t.Context(), s, runFlags{ttl: time.Hour}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(store.Dir, "supervisor", s.ID))
	if err != nil {
		t.Fatal(err)
	}
	var p monitorPlan
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatal(err)
	}
	if !p.Remove || !p.Deadline.Equal(now.Add(time.Hour)) {
		t.Fatalf("plan = %+v, want Remove=true Deadline=%v", p, now.Add(time.Hour))
	}
}

func TestDoctorIgnoresSymlinkedPubKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix symlink test")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SSH_AUTH_SOCK", "")
	t.Chdir(t.TempDir())
	key := filepath.Join(home, "id_ed25519")
	t.Setenv("SORTIE_SSH_KEY", key)
	priv, _, err := newDeployKey("20261212-120000")
	if err != nil {
		t.Fatal(err)
	}
	_, otherPub, err := newDeployKey("20261212-120001")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, priv, 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, "other.pub")
	if err := os.WriteFile(target, []byte(otherPub+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, key+".pub"); err != nil {
		t.Fatal(err)
	}
	out := &bytes.Buffer{}
	app := &App{Out: out, Err: &bytes.Buffer{}, Store: session.Store{Dir: filepath.Join(home, "state")}}
	_ = app.doctor(t.Context(), []string{"--backend=grok", "--profile=shell"})
	if !strings.Contains(out.String(), "ok    public key (derived from") {
		t.Fatalf("doctor output missing derived key check:\n%s", out)
	}
	if strings.Contains(out.String(), "does not match the private key") {
		t.Errorf("doctor followed symlinked .pub:\n%s", out)
	}
}

func TestControlStopWorksUnderNoclobber(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses bash")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".exit-code.stop"), []byte("stale\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "bash", "-C", "-c",
		`cd "$1" && : >| .stopped && if [ ! -f exit-code ]; then echo 143 >| .exit-code.stop && mv -f .exit-code.stop exit-code; fi`,
		"bash", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("stop under noclobber failed: %v (%s)", err, out)
	}
	b, err := os.ReadFile(filepath.Join(dir, "exit-code"))
	if err != nil || string(b) != "143\n" {
		t.Fatalf("exit-code = %q, %v; want 143", b, err)
	}
}

func TestStartMonitorRetriesReplacedAndMissingPlan(t *testing.T) {
	if !monitorSupported {
		t.Skip("detached supervision requires Unix")
	}
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	holdShared := func(t *testing.T, path string) (release func()) {
		t.Helper()
		ready := filepath.Join(filepath.Dir(path), "ready-"+filepath.Base(path))
		stop := filepath.Join(filepath.Dir(path), "stop-"+filepath.Base(path))
		cmd := exec.CommandContext(t.Context(), py, "-c",
			`import fcntl, os, sys, time
f = open(sys.argv[1], "rb")
fcntl.flock(f.fileno(), fcntl.LOCK_SH)
open(sys.argv[2], "wb").close()
while not os.path.exists(sys.argv[3]):
    time.sleep(0.01)
`, path, ready, stop)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(ready); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if _, err := os.Stat(ready); err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatal("shared flock holder never became ready")
		}
		return func() {
			_ = os.WriteFile(stop, nil, 0o600)
			_ = cmd.Wait()
		}
	}

	// Case 1: plan file removed while startMonitor paused on a shared probe.
	dir1 := t.TempDir()
	path1 := filepath.Join(dir1, "20261212-120001")
	if err := os.WriteFile(path1, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	release1 := holdShared(t, path1)
	oldExe, oldPause := monitorExe, monitorPause
	t.Cleanup(func() { monitorExe, monitorPause = oldExe, oldPause })
	spawned := false
	monitorExe = func() (string, error) { spawned = true; return exec.LookPath("true") }
	monitorPause = func() {
		_ = os.Remove(path1)
		release1()
	}
	running, err := startMonitor(path1, true)
	if !errors.Is(err, os.ErrNotExist) || running || spawned {
		t.Fatalf("removed plan: running=%v err=%v spawned=%v; want ErrNotExist, false, false", running, err, spawned)
	}

	// Case 2: plan file atomically replaced while startMonitor paused on a shared probe.
	dir2 := t.TempDir()
	path2 := filepath.Join(dir2, "20261212-120002")
	if err := os.WriteFile(path2, []byte("{\"v\":1}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	release2 := holdShared(t, path2)
	gotBody := filepath.Join(dir2, "fd3.txt")
	stub := filepath.Join(dir2, "stub-monitor")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\ncat <&3 > '"+gotBody+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	monitorExe = func() (string, error) { return stub, nil }
	replaced := false
	monitorPause = func() {
		if !replaced {
			replaced = true
			if err := writeMonitorJSON(path2, map[string]int{"v": 2}); err != nil {
				t.Errorf("replace plan: %v", err)
			}
			release2()
		}
	}
	running, err = startMonitor(path2, true)
	if err != nil || !running {
		t.Fatalf("replaced plan: running=%v err=%v; want true, nil", running, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(gotBody); err == nil && len(b) > 0 {
			if strings.TrimSpace(string(b)) != `{"v":2}` {
				t.Fatalf("monitor inherited stale inode: %q, want {\"v\":2}", b)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("stub monitor did not read replacement plan from fd 3")
}

func TestInventoryCommandIgnoresPreexistingMemoryEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX sh")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "uname"), []byte("#!/bin/sh\nif [ \"$1\" = -s ]; then echo Plan9; else echo amd64; fi\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "sh", "-c", inventoryCommand)
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "memory=999999999")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("inventoryCommand: %v", err)
	}
	inv := parseInventory(string(out))
	if inv.MemoryTotalKiB != nil {
		t.Fatalf("MemoryTotalKiB = %v, want nil (leaked env var)", *inv.MemoryTotalKiB)
	}
}

func TestLockBudgetCancelledContextReturnsImmediately(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	dir := t.TempDir()
	unlock, err := tryLockBudget(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err := lockBudget(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Fatalf("lockBudget(cancelled) = %v, want context.Canceled", err)
	}
}
