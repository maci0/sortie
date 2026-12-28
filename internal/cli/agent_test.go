package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/vm"
)

func buildTestAgent(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "sortie-agent")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, "../../cmd/sortie-agent")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build sortie-agent: %v\n%s", err, out)
	}
	return bin
}

func TestAgentDisabledByDefault(t *testing.T) {
	t.Setenv("SORTIE_AGENT", "")
	f := newFixture(t)
	f.s.Profile = "shell"
	f.s.Base, f.s.Workdir, f.s.Repo, f.s.Branch, f.s.Dir = "", "", "", "", ""
	if err := f.app.Store.Save(f.s); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.readStatus(t.Context(), f.s, false); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range f.srv.Commands() {
		if strings.Contains(cmd, "sortie-agent") {
			t.Fatalf("invoked sortie-agent when disabled: %s", cmd)
		}
	}
	if entries, _ := os.ReadDir(filepath.Join(f.srv.Home, ".sortie", "bin")); len(entries) != 0 {
		t.Fatalf("uploaded sortie-agent when disabled: %v", entries)
	}
}

func TestAgentRelativeEnvRefused(t *testing.T) {
	t.Setenv("SORTIE_AGENT", "relative/sortie-agent")
	var usage usageError
	if _, _, err := agentSpec(); !errors.As(err, &usage) {
		t.Fatalf("relative SORTIE_AGENT = %v, want usageError", err)
	}
}

func TestAgentOptInEndToEnd(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux /proc telemetry and health")
	}
	requireSyncTools(t)
	bin := buildTestAgent(t)
	t.Setenv("SORTIE_AGENT", bin)
	f := newFixture(t)
	f.s.Profile = "shell"
	f.s.Base, f.s.Workdir, f.s.Repo, f.s.Branch, f.s.Dir = "", "", "", "", ""
	if err := f.app.Store.Save(f.s); err != nil {
		t.Fatal(err)
	}
	out := &bytes.Buffer{}
	f.app.Out = out

	// Inspect via opt-in agent.
	res, err := f.app.readStatus(t.Context(), f.s, false)
	if err != nil || res.Inventory == nil || res.Inventory.LogicalCPUs == nil || *res.Inventory.LogicalCPUs == 0 {
		t.Fatalf("inspect via agent = %+v, %v", res, err)
	}
	// Verify agent binary was uploaded under content-addressed path.
	b, _ := os.ReadFile(bin)
	sum := sha256.Sum256(b)
	remoteBin := filepath.Join(f.srv.Home, ".sortie", "bin", "sortie-agent-"+hex.EncodeToString(sum[:])[:12])
	if _, err := os.Stat(remoteBin); err != nil {
		t.Fatalf("remote agent missing at %s: %v", remoteBin, err)
	}
	// Health via opt-in agent (fixture has exit-code=3).
	f.s.Profile = "bench"
	if err := f.app.Store.Save(f.s); err != nil {
		t.Fatal(err)
	}
	hr, err := probeHealthWith(t.Context(), f.s, f.app.openAgent)
	if err != nil || hr.Status != "failed" || hr.ExitCode == nil || *hr.ExitCode != 3 {
		t.Fatalf("health via agent = %+v, %v", hr, err)
	}
	// Stats --no-stream via opt-in agent.
	out.Reset()
	if err := f.app.stats(t.Context(), []string{"--no-stream", f.s.ID}); err != nil || !strings.Contains(out.String(), "CPU ") {
		t.Fatalf("stats via agent = %q, %v", out, err)
	}
	// Sync inspect via opt-in agent.
	local := t.TempDir()
	copyTestWrite(t, filepath.Join(local, "alpha"), "hello", 0o600)
	v, err := vm.Dial(t.Context(), connOf(f.s))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	n, err := syncTreeWith(t.Context(), v, local, "~/agent-sync", f.app.openAgent)
	if err != nil || n != 1 {
		t.Fatalf("sync via agent = %d, %v", n, err)
	}
	if n, err := syncTreeWith(t.Context(), v, local, "~/agent-sync", f.app.openAgent); err != nil || n != 0 {
		t.Fatalf("repeat sync via agent = %d, %v", n, err)
	}
	// Polling pools via opt-in agent.
	pool := newRunStatePool()
	pool.openAgent = f.app.openAgent
	defer pool.closeAll()
	if st, err := pool.state(t.Context(), f.s); err != nil || st != "exited 3" {
		t.Fatalf("runStatePool via agent = %q, %v", st, err)
	}
	if st, err := pool.state(t.Context(), f.s); err != nil || st != "exited 3" {
		t.Fatalf("runStatePool cached via agent = %q, %v", st, err)
	}
	f.s.Backend = "ssh"
	watchPool := newSSHWatchPool()
	watchPool.openAgent = f.app.openAgent
	defer watchPool.closeAll()
	if err := watchPool.probe(t.Context(), f.s, nil); err != nil {
		t.Fatalf("sshWatchPool via agent: %v", err)
	}
	if err := watchPool.probe(t.Context(), f.s, nil); err != nil {
		t.Fatalf("sshWatchPool cached via agent: %v", err)
	}
	// waitSession via opt-in agent (fixture has exit-code=3).
	f.s.Backend = "ssh"
	if err := f.app.Store.Save(f.s); err != nil {
		t.Fatal(err)
	}
	var code exitCode
	if err := f.app.waitSession(t.Context(), f.s, 0, false); !errors.As(err, &code) || code != 3 {
		t.Fatalf("waitSession via agent = %v, want exitCode(3)", err)
	}
}

func TestDoctorMuxAndAgentChecks(t *testing.T) {
	t.Setenv("SORTIE_MUX", "relative/mux.sock")
	t.Setenv("SORTIE_AGENT", "relative/sortie-agent")
	var out bytes.Buffer
	app := &App{Store: session.Store{Dir: t.TempDir()}, Out: &out, Err: &bytes.Buffer{}}
	_ = app.doctor(t.Context(), []string{"--backend=ssh", "--host=127.0.0.1:1", "--profile=shell"})
	got := out.String()
	if !strings.Contains(got, "FAIL  SSH mux socket (SORTIE_MUX)") {
		t.Fatalf("expected SORTIE_MUX FAIL in doctor:\n%s", got)
	}
	if !strings.Contains(got, "FAIL  opt-in guest helper (SORTIE_AGENT)") {
		t.Fatalf("expected SORTIE_AGENT FAIL in doctor:\n%s", got)
	}

	// Explicit valid SORTIE_AGENT reports ok; disabled SORTIE_MUX warns under --all.
	bin := filepath.Join(t.TempDir(), "sortie-agent")
	if err := os.WriteFile(bin, []byte("stub"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SORTIE_MUX", "off")
	t.Setenv("SORTIE_AGENT", bin)
	out.Reset()
	_ = app.doctor(t.Context(), []string{"--all", "--backend=ssh", "--host=127.0.0.1:1", "--profile=shell"})
	got = out.String()
	if !strings.Contains(got, "ok    opt-in guest helper ") {
		t.Fatalf("expected SORTIE_AGENT ok in doctor:\n%s", got)
	}
	if !strings.Contains(got, "warn  optional SSH connection mux (SORTIE_MUX)") {
		t.Fatalf("expected SORTIE_MUX disabled warn in doctor --all:\n%s", got)
	}

	// Unset SORTIE_AGENT warns under --all (disabled by default).
	t.Setenv("SORTIE_AGENT", "")
	out.Reset()
	_ = app.doctor(t.Context(), []string{"--all", "--backend=ssh", "--host=127.0.0.1:1", "--profile=shell"})
	if !strings.Contains(out.String(), "warn  optional guest helper (SORTIE_AGENT)") {
		t.Fatalf("expected optional SORTIE_AGENT warn in doctor --all:\n%s", out.String())
	}

	// SORTIE_AGENT=1 with no local binary warns.
	t.Setenv("SORTIE_AGENT", "1")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	out.Reset()
	_ = app.doctor(t.Context(), []string{"--backend=ssh", "--host=127.0.0.1:1", "--profile=shell"})
	if !strings.Contains(out.String(), "warn  opt-in guest helper (SORTIE_AGENT=1)") {
		t.Fatalf("expected SORTIE_AGENT=1 warn in doctor:\n%s", out.String())
	}

	// SORTIE_AGENT_DAEMON=1 with SORTIE_AGENT unset warns.
	t.Setenv("SORTIE_AGENT", "")
	t.Setenv("SORTIE_AGENT_DAEMON", "1")
	out.Reset()
	_ = app.doctor(t.Context(), []string{"--backend=ssh", "--host=127.0.0.1:1", "--profile=shell"})
	if !strings.Contains(out.String(), "warn  opt-in guest helper daemon (SORTIE_AGENT_DAEMON)") {
		t.Fatalf("expected SORTIE_AGENT_DAEMON ignored warn in doctor:\n%s", out.String())
	}
}

func TestAgentDaemonCLIAndSupervision(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux resident daemon")
	}
	bin := buildTestAgent(t)
	f := newFixture(t)
	f.s.Profile = "bench"
	f.s.Base, f.s.Workdir, f.s.Repo, f.s.Branch, f.s.Dir = "", "", "", "", ""
	if err := f.app.Store.Save(f.s); err != nil {
		t.Fatal(err)
	}
	out := &bytes.Buffer{}
	f.app.Out = out

	// Refused when SORTIE_AGENT is unset.
	t.Setenv("SORTIE_AGENT", "")
	if err := f.app.agentCmd(t.Context(), []string{"status", f.s.ID}); err == nil || !strings.Contains(err.Error(), "opt-in") {
		t.Fatalf("agent status while disabled = %v", err)
	}

	t.Setenv("SORTIE_AGENT", bin)
	t.Setenv("SORTIE_AGENT_DAEMON", "1")
	t.Cleanup(func() {
		f.app.Out = &bytes.Buffer{}
		_ = f.app.agentCmd(t.Context(), []string{"stop", "--force", f.s.ID})
	})

	// Register supervision plan via daemon and inspect status/events/metrics.
	f.app.registerGuestSupervision(t.Context(), f.s, runFlags{timeout: 5 * time.Minute})
	out.Reset()
	if err := f.app.agentCmd(t.Context(), []string{"status", f.s.ID}); err != nil || !strings.Contains(out.String(), "supervised  1\n") {
		t.Fatalf("agent status = %q, %v", out, err)
	}
	out.Reset()
	if err := f.app.agentCmd(t.Context(), []string{"events", "--limit=10", f.s.ID}); err != nil || !strings.Contains(out.String(), "supervise_started") {
		t.Fatalf("agent events = %q, %v", out, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		out.Reset()
		err := f.app.agentCmd(t.Context(), []string{"metrics", "--limit=10", f.s.ID})
		if err != nil {
			t.Fatalf("agent metrics = %q, %v", out, err)
		}
		if strings.Contains(out.String(), "%  ") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("agent metrics timed out waiting for first sample: %q", out)
		}
		time.Sleep(50 * time.Millisecond)
	}
	out.Reset()
	if err := f.app.agentCmd(t.Context(), []string{"stop", "--force", f.s.ID}); err != nil || !strings.Contains(out.String(), "stopped") {
		t.Fatalf("agent stop = %q, %v", out, err)
	}
}
