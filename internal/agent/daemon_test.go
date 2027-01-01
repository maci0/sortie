//go:build unix

package agent

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func waitUntil(t *testing.T, label string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", label)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func startTestDaemon(t *testing.T) (*Daemon, string, context.CancelFunc) {
	t.Helper()
	sockDir, err := os.MkdirTemp("/tmp", "sortie-ag-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sock := filepath.Join(sockDir, "daemon.sock")
	stateDir := t.TempDir()
	d := NewDaemon("test-ver", sock, stateDir)
	d.sampleEvery = 50 * time.Millisecond
	d.sup.tickEvery = 50 * time.Millisecond
	d.sup.retryBase = 50 * time.Millisecond

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	waitUntil(t, "daemon socket", func() bool {
		fi, err := os.Stat(sock)
		return err == nil && fi.Mode()&os.ModeSocket != 0
	})
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("daemon did not exit")
		}
	})
	return d, sock, cancel
}

func dialTestDaemon(t *testing.T, sock string) *Client {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		_ = ProxyStdio(ctx, sock, inR, outW)
		_ = outW.Close()
	}()
	c := NewClient(inW, outR, func() {
		cancel()
		_ = inW.Close()
		_ = outR.Close()
	})
	t.Cleanup(c.Close)
	return c
}

func TestDaemonRingBuffersAndProxy(t *testing.T) {
	_, sock, _ := startTestDaemon(t)
	c := dialTestDaemon(t, sock)

	var info DaemonInfoResult
	if err := c.Call(t.Context(), "daemon_info", nil, &info); err != nil {
		t.Fatal(err)
	}
	if info.Version != "test-ver" || info.PID <= 0 {
		t.Fatalf("unexpected daemon_info: %+v", info)
	}

	var mr MetricsHistoryResult
	if runtime.GOOS == "linux" {
		waitUntil(t, "metric samples", func() bool {
			return c.Call(t.Context(), "metrics_history", MetricsHistoryParams{Limit: 10}, &mr) == nil && len(mr.Samples) >= 1
		})
	} else if err := c.Call(t.Context(), "metrics_history", MetricsHistoryParams{Limit: 10}, &mr); err != nil || len(mr.Samples) != 0 {
		// stats requires Linux, so nothing is sampled elsewhere.
		t.Fatalf("metrics_history = %+v, %v, want no samples", mr, err)
	}

	var ev EventsResult
	if err := c.Call(t.Context(), "events", EventsParams{Limit: 10}, &ev); err != nil {
		t.Fatal(err)
	}
	if len(ev.Events) == 0 || ev.Events[0].Kind != "daemon_started" {
		t.Fatalf("events = %+v, want daemon_started", ev.Events)
	}

	// log_tail reads regular run.log and rejects symlinks.
	dir := t.TempDir()
	logPath := filepath.Join(dir, "run.log")
	if err := os.WriteFile(logPath, []byte("hello world"), 0o600); err != nil {
		t.Fatal(err)
	}
	var lt LogTailResult
	if err := c.Call(t.Context(), "log_tail", LogTailParams{Dir: dir, MaxBytes: 5}, &lt); err != nil {
		t.Fatal(err)
	}
	if lt.Content != "world" || !lt.Truncated || lt.Size != 11 {
		t.Fatalf("log_tail = %+v", lt)
	}
	symDir := t.TempDir()
	if err := os.Symlink(logPath, filepath.Join(symDir, "run.log")); err != nil {
		t.Fatal(err)
	}
	var rpcErr *RPCError
	if err := c.Call(t.Context(), "log_tail", LogTailParams{Dir: symDir}, &lt); !errors.As(err, &rpcErr) || rpcErr.Code != "symlink" {
		t.Fatalf("symlink log_tail = %v, want symlink RPCError", err)
	}
}

func TestDaemonSupervisionRestartAndTimeout(t *testing.T) {
	_, sock, _ := startTestDaemon(t)
	c := dialTestDaemon(t, sock)

	// Restart-on-failure: fail twice, succeed on third run.
	dir := t.TempDir()
	counter := filepath.Join(dir, "attempts")
	launchScript := "#!/usr/bin/env bash\n" +
		"n=$(cat " + counter + " 2>/dev/null || echo 0)\n" +
		"n=$((n + 1))\n" +
		"echo $n > " + counter + "\n" +
		"if [ \"$n\" -lt 3 ]; then echo 7 > " + filepath.Join(dir, "exit-code") + "; else echo 0 > " + filepath.Join(dir, "exit-code") + "; fi\n"
	if err := os.WriteFile(filepath.Join(dir, "launch.sh"), []byte(launchScript), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "exit-code"), []byte("7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(counter, []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var sup SupervisedStatus
	if err := c.Call(t.Context(), "supervise_set", SuperviseSpec{
		ID:         "restart-1",
		Dir:        dir,
		MaxRetries: 3,
	}, &sup); err != nil {
		t.Fatal(err)
	}
	// The daemon records a restart after launch.sh returns, which is after the script wrote its exit code.
	var ev EventsResult
	waitUntil(t, "the exit of the third run", func() bool {
		if err := c.Call(t.Context(), "events", EventsParams{SessionID: "restart-1", Limit: 20}, &ev); err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(ev.Events, func(e Event) bool { return e.Kind == "exited" && e.ExitCode != nil && *e.ExitCode == 0 })
	})
	restarts := 0
	for _, e := range ev.Events {
		if e.Kind == "restarting" {
			restarts++
		}
	}
	if restarts != 2 {
		t.Fatalf("restarts = %d, want 2 (events=%+v)", restarts, ev.Events)
	}

	// Timeout + cloud release file; daemon_stop refused without Force while active.
	tdir := t.TempDir()
	rel := filepath.Join(t.TempDir(), "release")
	if err := c.Call(t.Context(), "supervise_set", SuperviseSpec{
		ID:          "ttl-1",
		Dir:         tdir,
		TimeoutAt:   time.Now().Add(1 * time.Second).Unix(),
		ReleaseAt:   time.Now().Add(5 * time.Second).Unix(), // a daemon delayed past it would skip the timeout
		Cloud:       true,
		ReleaseFile: rel,
	}, &sup); err != nil {
		t.Fatal(err)
	}
	var rpcErr *RPCError
	var stopRes DaemonStopResult
	if err := c.Call(t.Context(), "daemon_stop", DaemonStopParams{Force: false}, &stopRes); !errors.As(err, &rpcErr) || rpcErr.Code != "active_supervision" {
		t.Fatalf("daemon_stop while active = %v, want active_supervision", err)
	}
	waitUntil(t, "timeout exit-code and release file", func() bool {
		b, err := os.ReadFile(filepath.Join(tdir, "exit-code"))
		_, rerr := os.Stat(rel)
		return err == nil && strings.TrimSpace(string(b)) == "143" && rerr == nil
	})
	waitUntil(t, "plan completion", func() bool {
		var list SuperviseListResult
		if c.Call(t.Context(), "supervise_list", nil, &list) != nil {
			return false
		}
		for _, item := range list.Items {
			if item.Spec.ID == "ttl-1" {
				return item.Done && item.TimedOut && item.Released
			}
		}
		return false
	})
	if err := c.Call(t.Context(), "daemon_stop", DaemonStopParams{Force: false}, &stopRes); err != nil || !stopRes.Stopped {
		t.Fatalf("daemon_stop after done = %+v, %v", stopRes, err)
	}
}
