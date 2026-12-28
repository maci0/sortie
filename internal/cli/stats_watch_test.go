package cli

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/sshtest"
)

func TestStatsWatchFallback(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux /proc telemetry")
	}
	a, s, out := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TERM", "xterm")
	for _, json := range []bool{false, true} {
		out.Reset()
		a.json = json
		ctx, cancel := context.WithCancel(t.Context())
		a.Sleep = func(ctx context.Context, _ time.Duration) error {
			cancel()
			return ctx.Err()
		}
		err := a.stats(ctx, []string{"--watch", s.ID})
		cancel()
		want := "CPU "
		if json {
			want = `"cpu_percent":`
		}
		if !errors.Is(err, context.Canceled) || !strings.Contains(out.String(), want) || strings.Contains(out.String(), "\x1b") {
			t.Fatalf("watch fallback (JSON %t): %q, %v", json, out, err)
		}
	}
}

func TestStatsWatchUsage(t *testing.T) {
	var out bytes.Buffer
	a := &App{Out: &out, Err: &out}
	for _, args := range [][]string{
		{"--watch", "--no-stream"},
		{"--watch", "--all", "worker"},
	} {
		var usage usageError
		if err := a.stats(t.Context(), args); !errors.As(err, &usage) {
			t.Fatalf("stats %v: %v, want usage error", args, err)
		}
	}
	if err := a.dispatch(t.Context(), []string{"stats", "--help"}); err != nil || !strings.Contains(out.String(), "--watch") {
		t.Fatalf("stats help: %q, %v", &out, err)
	}
}

func TestStatsWatchRefresh(t *testing.T) {
	var out bytes.Buffer
	a := &App{Out: &out}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rounds := 0
	a.Sleep = func(ctx context.Context, _ time.Duration) error {
		rounds++
		if rounds == 2 {
			cancel()
		}
		return ctx.Err()
	}
	targets := func() ([]*session.Session, error) {
		if rounds == 0 {
			return nil, nil
		}
		return []*session.Session{{ID: "1207-150000", Addr: "invalid address", Transport: session.TransportSSH}}, nil
	}
	err := a.watchStats(ctx, targets, func() (int, int, error) { return 100, 5, nil })
	output := out.String()
	if !errors.Is(err, context.Canceled) || !strings.HasPrefix(output, statsEnterScreen) ||
		!strings.HasSuffix(output, statsLeaveScreen) || strings.Count(output, statsHome) != 3 ||
		!strings.Contains(output, "No saved sessions") || !strings.Contains(output, "1207-150000") || !strings.Contains(output, "no data") {
		t.Fatalf("watch refresh: %q, %v", output, err)
	}
}

func TestStatsWatchCancelDuringProbe(t *testing.T) {
	client, server := t.TempDir(), t.TempDir()
	t.Setenv("HOME", client)
	t.Setenv("SORTIE_SSH_KEY", filepath.Join(client, ".ssh", "id_ed25519"))
	t.Setenv("SSH_AUTH_SOCK", "")
	sshtest.Start(t, client, server)
	knownHosts, err := os.ReadFile(filepath.Join(client, ".ssh", "known_hosts"))
	if err != nil {
		t.Fatal(err)
	}
	_, hostKey, _ := strings.Cut(strings.TrimSpace(string(knownHosts)), " ")

	// Accept TCP and stall the SSH handshake until watch is canceled.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	done := make(chan struct{})
	defer close(done)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			defer conn.Close()
			_ = conn.SetReadDeadline(time.Now().Add(time.Minute))
			if _, err = conn.Read(make([]byte, 1)); err != nil {
				return
			}
			cancel()
			<-done
		}
	}()
	var out bytes.Buffer
	a := &App{Out: &out}
	targets := func() ([]*session.Session, error) {
		return []*session.Session{{ID: "1207-150000", Addr: listener.Addr().String(), Transport: session.TransportSSH, User: "tester",
			HostKey: hostKey}}, nil
	}
	start := time.Now() // an ignored cancellation lasts until the 45 s dial limit
	err = a.watchStats(ctx, targets, func() (int, int, error) { return 80, 3, nil })
	if time.Since(start) >= 30*time.Second || !errors.Is(err, context.Canceled) || !strings.HasSuffix(out.String(), statsLeaveScreen) ||
		strings.Contains(out.String(), "unavailable") {
		t.Fatalf("watch cancellation: %q, %v", &out, err)
	}
}

func TestStatsFrameBounds(t *testing.T) {
	rows := []string{"ID           CPU", "1207-150000  20%", "1207-150001  50%"}
	for _, tc := range []struct {
		width, height int
		want          []string
	}{
		{15, 2, []string{"Sortie stats  ", "ID           C"}},
		{80, 3, []string{"Sortie stats  |  2 sessions  |  1 more  |  Ctrl-C to stop", rows[0], rows[1]}},
		{80, 5, append([]string{"Sortie stats  |  2 sessions  |  Ctrl-C to stop", ""}, rows...)},
	} {
		want := statsHome + strings.Join(tc.want, statsClearLine+"\r\n") + statsClearLine + statsClearRest
		if frame := statsFrame("2 sessions", "", rows, tc.width, tc.height, false); frame != want {
			t.Errorf("%dx%d frame: %q, want %q", tc.width, tc.height, frame, want)
		}
	}
	if frame := statsFrame("2 sessions", "", rows, 15, 2, true); !strings.Contains(frame, styleBold+"Sortie stats  "+styleReset) {
		t.Errorf("styled frame cuts an escape sequence: %q", frame)
	}
}

func TestStatsWatchReusesConnectionAndChannel(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux /proc telemetry")
	}
	f := newFixture(t)
	out := &bytes.Buffer{}
	f.app.Out = out
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rounds := 0
	f.app.Sleep = func(ctx context.Context, _ time.Duration) error {
		rounds++
		if rounds == 2 {
			cancel()
		}
		return ctx.Err()
	}
	beforeConns := f.srv.Conns()
	beforeCmds := len(f.srv.Commands())
	err := f.app.watchStats(ctx, f.app.Store.List, func() (int, int, error) { return 120, 5, nil })
	if !errors.Is(err, context.Canceled) || strings.Count(out.String(), "% ") != 2 {
		t.Fatalf("watchStats: %q, %v", out, err)
	}
	if got := f.srv.Conns() - beforeConns; got != 1 {
		t.Errorf("connections = %d, want 1", got)
	}
	if got := len(f.srv.Commands()) - beforeCmds; got != 1 {
		t.Errorf("commands = %d, want 1", got)
	}
}
