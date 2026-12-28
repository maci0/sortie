package cli

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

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

// statsPast is n readings one second apart with 1 MiB received and 1 KiB sent between them.
func statsPast(n int, cpu uint64) []statsReading {
	past := make([]statsReading, n)
	for i := range past {
		past[i] = statsReading{at: time.Unix(int64(i), 0), ok: true,
			fields: [len(statKeys)]uint64{cpu, 6 << 20, 8 << 20, 10 << 20, 100 << 20, uint64(i) << 20, uint64(i) << 10}}
	}
	return past
}

var sgr = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func TestStatsRowsFitTheTerminal(t *testing.T) {
	one := []*session.Session{{ID: "20261207-150000", Name: "worker"}}
	two := append(slices.Clone(one), &session.Session{ID: "20261207-150001", Name: "trainer"})
	readings := map[string][]statsReading{one[0].ID: statsPast(300, 100), two[1].ID: statsPast(3, 7)}
	for _, sessions := range [][]*session.Session{one, two} {
		for width := 2; width <= 260; width++ {
			for _, height := range []int{1, 3, 5, 9, 10, 13, 24, 60} {
				for _, styled := range []bool{false, true} {
					frame := statsFrame("", "", statsRows(sessions, readings, width, height, styled, true), width, height, styled)
					if !utf8.ValidString(frame) {
						t.Fatalf("%dx%d frame is not UTF-8: %q", width, height, frame)
					}
					frame = strings.NewReplacer(statsHome, "", statsClearLine, "", statsClearRest, "").Replace(frame)
					lines := strings.Split(sgr.ReplaceAllString(frame, ""), "\r\n")
					if len(lines) > height || strings.Contains(frame, "\x1b") != styled {
						t.Fatalf("%dx%d frame has %d lines, escapes %t: %q", width, height, len(lines), !styled, frame)
					}
					for _, l := range lines {
						if n := utf8.RuneCountInString(l); n >= width || strings.Contains(l, "\x1b") {
							t.Fatalf("%dx%d frame has a line of %d columns: %q", width, height, n, l)
						}
					}
				}
			}
		}
	}
}

func TestStatsRowsColumns(t *testing.T) {
	const height = 24
	two := []*session.Session{{ID: "20261207-150000", Name: "worker"}, {ID: "20261207-150001", Name: "gone"}}
	down := statsPast(3, 50)
	down[2] = statsReading{at: down[2].at}
	readings := map[string][]statsReading{two[0].ID: statsPast(3, 50), two[1].ID: down}
	for _, tc := range []struct {
		sessions []*session.Session
		width    int
		graphs   bool
		want     string
	}{
		{two, 200, true, "ID NAME CPU CPU HISTORY RAM DISK RX/S TX/S RX TX"},
		{two, 200, false, "ID NAME CPU RAM DISK RX/S TX/S RX TX"},
		{two, 110, true, "ID NAME CPU CPU HISTORY RAM DISK RX/S TX/S"},
		{two, 80, true, "ID NAME CPU CPU HISTORY RAM DISK"},
		{two, 60, true, "ID NAME CPU RAM DISK"},
		{two[:1], 200, true, "ID NAME CPU RAM DISK RX/S TX/S RX TX"},
		{two[:1], 80, true, "ID CPU RAM DISK RX/S TX/S"},
	} {
		rows := statsRows(tc.sessions, readings, tc.width, height, false, tc.graphs)
		if got := strings.Join(strings.Fields(rows[0]), " "); got != tc.want {
			t.Errorf("%d sessions at %d columns, graphs %t: %q, want %q", len(tc.sessions), tc.width, tc.graphs, got, tc.want)
		}
		if !tc.graphs && strings.ContainsAny(strings.Join(rows, ""), "▄━─") {
			t.Errorf("graphs without support for them: %q", rows)
		}
	}
	rows := statsRows(two, readings, 200, height, false, true)
	for i, want := range []string{
		"20261207-150000  worker   50%  " + strings.Repeat(" ", statsMaxGraph-3) + "▄▄▄  6.0/8.0 GiB  ━━━━━━━━──  10.0/100.0 GiB  ━─────────     1.0 MiB     1.0 KiB  2.0 MiB  2.0 KiB",
		"20261207-150001  gone       -  " + strings.Repeat(" ", statsMaxGraph-3) + "▄▄       no data" + strings.Repeat(" ", 15+meterWidth+2) + "-" + strings.Repeat(" ", 11+meterWidth+2) + "-           -        -        -",
	} {
		if rows[i+1] != want {
			t.Errorf("row %d:\n%q, want\n%q", i, rows[i+1], want)
		}
	}
}

func TestStatsCharts(t *testing.T) {
	past := statsPast(90, 50)
	past[88] = statsReading{at: past[88].at}
	want := []string{
		"",
		"CPU  100%  " + strings.Repeat(" ", 40),
		"      50%  " + strings.Repeat("▄", 38) + " ▄",
		"       0%  " + strings.Repeat("█", 38) + " █",
		"",
		"RAM  100%  " + strings.Repeat("▂", 38) + " ▂",
		"      50%  " + strings.Repeat("█", 38) + " █",
		"       0%  " + strings.Repeat("█", 38) + " █",
		"           39s ago" + strings.Repeat(" ", 30) + "now",
	}
	if got := statsCharts(past, 51, 10, false); !slices.Equal(got, want) {
		t.Errorf("charts:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got := statsCharts(past, 51, 8, false); len(got) != 7 || strings.Contains(strings.Join(got, ""), "RAM") {
		t.Errorf("one chart in 8 lines: %q", got)
	}
	for _, size := range [][2]int{{51, 4}, {40, 10}, {51, -1}} {
		if got := statsCharts(past, size[0], size[1], false); got != nil {
			t.Errorf("charts in %v: %q", size, got)
		}
	}
	for n, end := range map[int]string{0: "now", 1: "now", 12: "11s ago  now"} { // short of room for both ends below 12
		got := statsCharts(statsPast(n, 0), 51, 10, false)
		if last := got[len(got)-1]; strings.TrimLeft(last, " ") != end || len(last) != 51 {
			t.Errorf("time axis of %d readings: %q, want %q at the right", n, last, end)
		}
	}
}

func TestStatsRates(t *testing.T) {
	past := statsPast(4, 0)
	past[2] = statsReading{at: past[2].at} // a failed sample: the rate covers both seconds
	restarted := statsPast(2, 0)
	restarted[0].fields[5] = 5 << 20
	still := statsPast(2, 0)
	still[1].at = still[0].at
	for name, tc := range map[string]struct {
		past   []statsReading
		rx, tx string
	}{
		"steady":     {statsPast(3, 0), "1.0 MiB", "1.0 KiB"},
		"after gap":  {past, "1.0 MiB", "1.0 KiB"},
		"first":      {statsPast(1, 0), "", ""},
		"restarted":  {restarted, "", "1.0 KiB"},
		"same clock": {still, "", ""},
	} {
		if rx, tx := statsRates(tc.past); rx != tc.rx || tx != tc.tx {
			t.Errorf("%s: %q and %q, want %q and %q", name, rx, tx, tc.rx, tc.tx)
		}
	}
}

// The dashboard keeps readings between rounds and forgets those of a session that leaves the list.
func TestStatsWatchKeepsReadings(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux /proc telemetry")
	}
	t.Setenv("TERM", "xterm")
	t.Setenv("LC_ALL", "C.UTF-8")
	f := newFixture(t)
	out := &bytes.Buffer{}
	f.app.Out = out
	clock := time.Unix(0, 0)
	f.app.Now = func() time.Time { clock = clock.Add(time.Second); return clock }
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rounds := 0
	f.app.Sleep = func(ctx context.Context, _ time.Duration) error {
		if rounds++; rounds == 16 {
			cancel()
		}
		return ctx.Err()
	}
	targets := func() ([]*session.Session, error) {
		if rounds == 2 {
			return nil, nil
		}
		return f.app.Store.List()
	}
	if err := f.app.watchStats(ctx, targets, func() (int, int, error) { return 100, 24, nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	frames := strings.Split(out.String(), statsHome)
	if last := frames[len(frames)-1]; !strings.Contains(last, "12s ago") || !strings.Contains(last, "RX/S") {
		t.Errorf("last frame: %q", last)
	}
}

func TestCutLine(t *testing.T) {
	line := styleBold + "añb" + styleReset + "cd"
	for columns, want := range []string{
		styleBold + styleReset, styleBold + "a" + styleReset, styleBold + "añ" + styleReset,
		styleBold + "añb" + styleReset + styleReset, styleBold + "añb" + styleReset + "c" + styleReset, line, line,
	} {
		if got := cutLine(line, columns); got != want {
			t.Errorf("cut to %d columns: %q, want %q", columns, got, want)
		}
	}
	if got := cutLine("plain", 2); got != "pl" {
		t.Errorf("cut plain text: %q", got)
	}
}
