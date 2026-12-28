package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func TestStatsAllSnapshot(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux /proc telemetry")
	}
	a, s, out := streamCmdFixture(t)
	other := *s
	other.ID = "1207-150001"
	for _, target := range []string{s.ID, other.ID} {
		other.ID = target
		if err := a.Store.SaveNew(&other); err != nil {
			t.Fatal(err)
		}
	}
	a.json = true
	if err := a.dispatch(t.Context(), []string{"stats", "--all", "--no-stream"}); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected two samples: %s", out)
	}
	seen := make(map[string]bool)
	for _, line := range lines {
		var sample struct {
			ID        string `json:"id"`
			CPUBusy   *uint  `json:"cpu_percent"`
			MemoryKiB uint   `json:"memory_total_kib"`
		}
		if err := json.Unmarshal([]byte(line), &sample); err != nil || sample.CPUBusy == nil || *sample.CPUBusy > 100 || sample.MemoryKiB == 0 {
			t.Fatalf("invalid sample: %s, %v", line, err)
		}
		seen[sample.ID] = true
	}
	if !seen[s.ID] || !seen[other.ID] {
		t.Fatalf("missing session samples: %s", out)
	}
}

func TestStatsAllStream(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux /proc telemetry")
	}
	a, s, out := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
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
	err := a.stats(ctx, []string{"--all"})
	if !errors.Is(err, context.Canceled) || strings.Count(out.String(), "CPU ") != 2 {
		t.Fatalf("stats stream: %q, %v", out, err)
	}
}

func TestStatsStreamReusesConnectionAndChannel(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux /proc telemetry")
	}
	for _, args := range [][]string{{"--all"}, nil} {
		name := "single"
		if len(args) > 0 {
			name = "all"
		}
		t.Run(name, func(t *testing.T) {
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
			runArgs := args
			if len(runArgs) == 0 {
				runArgs = []string{f.s.ID}
			}
			err := f.app.stats(ctx, runArgs)
			if !errors.Is(err, context.Canceled) || strings.Count(out.String(), "CPU ") != 2 {
				t.Fatalf("stats %v: %q, %v", runArgs, out, err)
			}
			if got := f.srv.Conns() - beforeConns; got != 1 {
				t.Errorf("connections = %d, want 1", got)
			}
			if got := len(f.srv.Commands()) - beforeCmds; got != 1 {
				t.Errorf("commands = %d, want 1", got)
			}
		})
	}
}

// writeNewerRecord saves a session record with a field this version refuses.
func writeNewerRecord(t *testing.T, store session.Store, id string) {
	t.Helper()
	if err := os.MkdirAll(store.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store.Dir, id+".json"), []byte(`{"id":"`+id+`","backend":"ssh","field_of_a_newer_version":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

// As in ls, a record that cannot be read is named and hides no other session.
func TestStatsAllBesideUnreadableRecord(t *testing.T) {
	const newer = "1207-155554"
	a, s, out := streamCmdFixture(t)
	errOut := &bytes.Buffer{}
	a.Err = errOut
	writeNewerRecord(t, a.Store, newer)
	size := func() (int, int, error) { return 200, 5, nil }
	for name, err := range map[string]error{"stats": a.stats(t.Context(), []string{"--all", "--no-stream"}), "dashboard": a.watchStats(t.Context(), a.Store.List, size)} {
		if err == nil || !strings.Contains(err.Error(), newer) {
			t.Errorf("%s without a readable record: %v", name, err)
		}
	}
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a.Sleep = func(ctx context.Context, _ time.Duration) error { cancel(); return ctx.Err() }
	out.Reset()
	if err := a.watchStats(ctx, a.Store.List, size); !errors.Is(err, context.Canceled) ||
		!strings.Contains(out.String(), "\r\n"+s.ID+"  ") || !strings.Contains(out.String(), "\r\nwarning: session "+newer) {
		t.Errorf("dashboard: %q, %v", out, err)
	}

	if runtime.GOOS != "linux" { // the samples need /proc
		return
	}
	out.Reset()
	if err := a.stats(t.Context(), []string{"--all", "--no-stream"}); err != nil || !strings.HasPrefix(out.String(), s.ID+"  CPU ") {
		t.Errorf("stats: %q, %v", out, err)
	}
	if got := errOut.String(); !strings.HasPrefix(got, "warning: session "+newer) || strings.Count(got, "\n") != 1 {
		t.Errorf("stats warned %q, want one line that names %s", got, newer)
	}
}

func TestStatsStreamWarnsOnce(t *testing.T) {
	a, s, _ := streamCmdFixture(t)
	errOut := &bytes.Buffer{}
	a.Err = errOut
	s.Addr = closedAddr(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rounds := 0
	a.Sleep = func(ctx context.Context, _ time.Duration) error {
		if rounds++; rounds == 3 {
			cancel()
		}
		return ctx.Err()
	}
	if err := a.stats(ctx, []string{"--all"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if want := "warning: " + s.ID + ": stats unavailable\n"; rounds != 3 || errOut.String() != want {
		t.Errorf("after %d rounds stderr is %q, want %q", rounds, errOut, want)
	}
}

// closedAddr is a loopback address that refuses connections.
func closedAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}
