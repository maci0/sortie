//go:build linux

package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalMuxAndAgent(t *testing.T) {
	if os.Getenv("SORTIE_SSH_E2E") != "1" {
		t.Skip("run scripts/e2e/ssh.sh to opt in")
	}
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal("tmux is required")
	}
	binDir := t.TempDir()
	binary := filepath.Join(binDir, "sortie")
	agentBinary := filepath.Join(binDir, "sortie-agent")
	for _, target := range []struct{ out, pkg string }{
		{binary, "./cmd/sortie"},
		{agentBinary, "./cmd/sortie-agent"},
	} {
		build := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-o", target.out, target.pkg)
		build.Dir = "../.."
		build.Env = append(os.Environ(), "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", target.pkg, err, out)
		}
	}

	t.Run("mux_reuses_connection_and_evicts", func(t *testing.T) {
		f := newFixture(t, binary, tmux)
		sockDir, err := os.MkdirTemp("/tmp", "sortie-mux-e2e-")
		if err != nil {
			t.Fatal(err)
		}
		sock := filepath.Join(sockDir, "mux.sock")
		f.env = append(f.env, "SORTIE_MUX="+sock)
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, f.binary, "mux", "stop")
			cmd.Env, cmd.Dir = f.env, f.work
			_ = cmd.Run()
			_ = os.RemoveAll(sockDir)
		})

		f.expect(t, 0, "mux", "start", "--idle=30s")
		id := f.launch(t, "-d", "shell")

		before := f.proxy.accepted.Load()
		f.expect(t, 0, "inspect", id)
		f.expect(t, 0, "stats", "--no-stream", id)
		f.expect(t, 0, "exec", id, "--", "true")
		f.expect(t, 0, "exec", id, "--", "echo", "hi")
		if delta := f.proxy.accepted.Load() - before; delta > 1 {
			t.Fatalf("mux opened %d new TCP connections for 4 CLI invocations, want <= 1", delta)
		}

		var st struct {
			Running     bool `json:"running"`
			Connections []struct {
				ID string `json:"id"`
			} `json:"connections"`
		}
		raw := f.expect(t, 0, "-o", "json", "mux", "status")
		if err := json.Unmarshal(raw, &st); err != nil || !st.Running || len(st.Connections) == 0 {
			t.Fatalf("mux status = %s (%v), want running with >= 1 connection", raw, err)
		}

		f.expect(t, 0, "rm", id)
		f.expect(t, 0, "mux", "stop")
		raw = f.expect(t, 0, "-o", "json", "mux", "status")
		if err := json.Unmarshal(raw, &st); err != nil || st.Running {
			t.Fatalf("mux status after stop = %s (%v), want running=false", raw, err)
		}
	})

	t.Run("agent_opt_in_e2e", func(t *testing.T) {
		f := newFixture(t, binary, tmux)
		baseEnv := append([]string(nil), f.env...)

		// Default (SORTIE_AGENT unset): never uploads or runs sortie-agent.
		id := f.launch(t, "-d", "shell")
		f.expect(t, 0, "inspect", id)
		absent(t, filepath.Join(f.server, ".sortie", "bin"))
		f.expect(t, 0, "rm", id)

		// Explicit SORTIE_AGENT=<binary>.
		f.env = append(append([]string(nil), baseEnv...), "SORTIE_AGENT="+agentBinary)
		worker := filepath.Join(f.work, "worker.sh")
		write(t, worker, []byte("#!/bin/sh\nexit 0\n"), 0o700)
		id = f.launch(t, "-d", worker)
		f.expect(t, 0, "wait", "--interval=100ms", id)
		f.expect(t, 0, "inspect", id)
		f.expect(t, 0, "stats", "--no-stream", id)
		f.expect(t, 0, "health", id)

		agentBytes := read(t, agentBinary)
		sum := sha256.Sum256(agentBytes)
		remoteAgent := filepath.Join(f.server, ".sortie", "bin", "sortie-agent-"+hex.EncodeToString(sum[:])[:12])
		if _, err := os.Stat(remoteAgent); err != nil {
			t.Fatalf("expected content-addressed agent at %s: %v", remoteAgent, err)
		}

		source := filepath.Join(f.work, "source")
		target := filepath.Join(f.server, "agent-sync")
		if err := os.MkdirAll(source, 0o700); err != nil {
			t.Fatal(err)
		}
		first := filepath.Join(source, "one")
		second := filepath.Join(source, "two")
		write(t, first, []byte("v1\n"), 0o600)
		write(t, second, []byte("keep\n"), 0o600)
		checkSync := func(want int) {
			t.Helper()
			out := f.expect(t, 0, "-o", "json", "sync", id, source, target)
			var reply struct {
				Uploaded *int `json:"uploaded"`
			}
			if err := json.Unmarshal(out, &reply); err != nil || reply.Uploaded == nil || *reply.Uploaded != want {
				t.Fatalf("sync uploaded = %s (%v), want %d", out, err, want)
			}
		}
		checkSync(2)
		write(t, first, []byte("v2\n"), 0o600)
		checkSync(1)
		checkSync(0)

		// SORTIE_AGENT=1 auto-discovers sortie-agent beside sortie with no warning.
		f.env = append(append([]string(nil), baseEnv...), "SORTIE_AGENT=1")
		_, stderr, code := f.cli(t, "inspect", id)
		if code != 0 || strings.Contains(stderr, "falling back to SSH shell") {
			t.Fatalf("SORTIE_AGENT=1 inspect: exit %d, stderr=%q", code, stderr)
		}
		f.expect(t, 0, "rm", id)
	})

	t.Run("agent_daemon_offline_supervision", func(t *testing.T) {
		f := newFixture(t, binary, tmux)
		f.env = append(f.env, "SORTIE_AGENT="+agentBinary, "SORTIE_AGENT_DAEMON=1")
		worker := filepath.Join(f.work, "sleep.sh")
		write(t, worker, []byte("#!/bin/sh\nexec sleep 90\n"), 0o700)
		id := f.launch(t, "-d", "--timeout=5s", worker)
		exitPath := filepath.Join(f.server, ".sortie", id, "exit-code")
		eventually(t, "workload to start", func() bool {
			_, err := os.Stat(filepath.Join(f.server, ".sortie", id, "running"))
			return err == nil
		})

		// Simulate laptop sleep/disconnect while the guest daemon enforces --timeout.
		f.proxy.offline.Store(true)
		eventually(t, "guest daemon to stop workload while offline", func() bool {
			b, err := os.ReadFile(exitPath)
			return err == nil && strings.TrimSpace(string(b)) == "143"
		})
		f.proxy.offline.Store(false)

		raw := f.expect(t, 0, "-o", "json", "agent", "events", id)
		if !strings.Contains(string(raw), `"timed_out"`) {
			t.Fatalf("expected timed_out event in %s", raw)
		}
		var metrics struct {
			Samples []struct {
				Timestamp int64 `json:"timestamp"`
			} `json:"samples"`
		}
		raw = f.expect(t, 0, "-o", "json", "agent", "metrics", id)
		if err := json.Unmarshal(raw, &metrics); err != nil || len(metrics.Samples) == 0 {
			t.Fatalf("expected buffered metric samples, got %s (%v)", raw, err)
		}
		f.expect(t, 0, "agent", "stop", "--force", id)
		f.expect(t, 0, "rm", id)
	})
}
