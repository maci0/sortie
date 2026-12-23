//go:build unix

package cli

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maci0/sortie/internal/session"
)

// freePorts returns n free loopback ports.
func freePorts(t *testing.T, n int) []string {
	t.Helper()
	var list []string
	for range n {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		_, port, _ := net.SplitHostPort(l.Addr().String())
		list = append(list, port)
	}
	return list
}

func listening(port string) bool {
	c, err := net.DialTimeout("tcp4", "127.0.0.1:"+port, time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// tunnelsUp replaces the fixture's poll sleep: once every port listens, it runs done.
func tunnelsUp(f *fixture, ports []string, done func()) *bool {
	up := new(bool)
	f.app.Sleep = func(ctx context.Context, _ time.Duration) error {
		if !*up && !slices.ContainsFunc(ports, func(p string) bool { return !listening(p) }) {
			*up = true
			done()
		}
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Millisecond):
		}
		return ctx.Err()
	}
	return up
}

func TestForegroundPublishesEveryPort(t *testing.T) {
	f := keptWorkload(t)
	p := freePorts(t, 2)
	up := tunnelsUp(f, p, func() {
		if err := os.WriteFile(filepath.Join(f.remoteD, "exit-code"), []byte("0\n"), 0o600); err != nil {
			t.Error(err)
		}
		if err := os.WriteFile(filepath.Join(f.srv.Home, "stopped"), nil, 0o600); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	err := f.app.finishRun(ctx, f.s, runFlags{publish: []string{p[0] + ":80", p[1] + ":81"}})
	if err != exitCode(0) || !*up {
		t.Fatalf("finishRun = %v, both ports up: %t", err, *up)
	}
	if listening(p[0]) || listening(p[1]) {
		t.Error("a tunnel outlived the run")
	}
}

// One tunnel that cannot listen ends the run and the other tunnel, and keeps the session.
func TestForegroundPublishFailureStopsAll(t *testing.T) {
	f := keptWorkload(t)
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	_, taken, _ := net.SplitHostPort(busy.Addr().String())
	free := freePorts(t, 1)[0]
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	err = f.app.finishRun(ctx, f.s, runFlags{publish: []string{free + ":80", taken + ":81"}})
	if err == nil || !strings.Contains(err.Error(), "port forwarding stopped, kept session") || !strings.Contains(err.Error(), "address already in use") {
		t.Fatalf("finishRun = %v", err)
	}
	if listening(free) || !f.app.Store.Exists(f.s.ID) {
		t.Error("the other tunnel is still up or the session is gone")
	}
}

func TestMonitorPublishesEveryPort(t *testing.T) {
	for _, old := range []bool{false, true} {
		f := keptWorkload(t)
		p := freePorts(t, 2)
		plan := monitorPlan{Created: f.s.Created, Publish: p[0] + ":80", PublishMore: []string{p[1] + ":81"}}
		if old { // a plan as 0.31.0 stored it
			p = p[:1]
			created, _ := json.Marshal(f.s.Created)
			plan = monitorPlan{}
			stored := `{"Created":` + string(created) + `,"Deadline":"0001-01-01T00:00:00Z","Remove":false,"Expires":"0001-01-01T00:00:00Z","Publish":"` + p[0] + `:80","Retries":0}`
			if err := json.Unmarshal([]byte(stored), &plan); err != nil {
				t.Fatal(err)
			}
		}
		path := filepath.Join(f.app.Store.Dir, "supervisor", f.s.ID)
		if err := writeMonitorJSON(path, plan); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		up := tunnelsUp(f, p, cancel)
		runMonitor(ctx, f.app, f.s.ID, path, plan, func() bool { return true })
		cancel()
		if !*up {
			t.Errorf("old plan %t: not every port was forwarded", old)
		}
		if slices.ContainsFunc(p, listening) {
			t.Errorf("old plan %t: a tunnel outlived the monitor", old)
		}
	}
}

// offlineTunnels returns an app and a session whose machine refuses connections, so a tunnel sleeps
// one second before its first retry. A workload poll sleeps two.
func offlineTunnels(t *testing.T) (a *App, s *session.Session) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SORTIE_SSH_KEY", filepath.Join(t.TempDir(), "missing"))
	t.Setenv("SSH_AUTH_SOCK", "")
	a = &App{Out: io.Discard, Err: io.Discard, Store: session.Store{Dir: t.TempDir()}}
	s = &session.Session{ID: "1207-150000", Backend: "ssh", Transport: session.TransportSSH, Addr: "127.0.0.1:1", User: "u", Profile: "custom", Keep: true, Created: time.Now().UTC().Round(0)}
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	return a, s
}

// waitsForTunnel runs f, cancels it after three workload polls and fails unless f starts one tunnel
// and returns only after that tunnel ended.
func waitsForTunnel(t *testing.T, a *App, f func(ctx context.Context)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		release, returned := make(chan struct{}), make(chan struct{})
		var starts atomic.Int32
		polls := 0
		a.Sleep = func(ctx context.Context, d time.Duration) error {
			if d == time.Second { // a tunnel's first retry
				starts.Add(1)
				<-ctx.Done()
				<-release
				return ctx.Err()
			}
			synctest.Wait() // every tunnel started so far is in its retry
			if polls++; polls == 3 {
				cancel()
			}
			return ctx.Err()
		}
		go func() {
			defer close(returned)
			f(ctx)
		}()
		<-ctx.Done()
		synctest.Wait()
		select {
		case <-returned:
			t.Error("returned before its tunnel ended")
		default:
		}
		close(release)
		<-returned
		if n := starts.Load(); n != 1 || polls != 3 {
			t.Errorf("%d tunnel starts in %d polls, want 1 in 3", n, polls)
		}
	})
}

func TestMonitorStartsTunnelOnceAndWaits(t *testing.T) {
	a, s := offlineTunnels(t)
	path := filepath.Join(a.Store.Dir, "supervisor", s.ID)
	plan := monitorPlan{Created: s.Created, Publish: freePorts(t, 1)[0] + ":80"}
	if err := writeMonitorJSON(path, plan); err != nil {
		t.Fatal(err)
	}
	waitsForTunnel(t, a, func(ctx context.Context) {
		runMonitor(ctx, a, s.ID, path, plan, func() bool { return true })
	})
}

func TestForegroundRunWaitsForTunnel(t *testing.T) {
	a, s := offlineTunnels(t)
	f := runFlags{publish: []string{freePorts(t, 1)[0] + ":80"}}
	waitsForTunnel(t, a, func(ctx context.Context) { _ = a.finishRun(ctx, s, f) })
}

func TestSchedulePlansEveryPort(t *testing.T) {
	old := monitorExe
	t.Cleanup(func() { monitorExe = old })
	monitorExe = func() (string, error) { return exec.LookPath("true") }
	f := newFixture(t)
	for _, tc := range []struct {
		publish []string
		first   string
		more    []string
		stored  bool // PublishMore appears in the file
	}{
		{nil, "", nil, false},
		{[]string{"1:2"}, "1:2", nil, false},
		{[]string{"1:2", "3:4", "5:6"}, "1:2", []string{"3:4", "5:6"}, true},
	} {
		if err := f.app.schedule(t.Context(), f.s, runFlags{publish: tc.publish}); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(f.app.Store.Dir, "supervisor", f.s.ID))
		var p monitorPlan
		if err != nil || json.Unmarshal(b, &p) != nil || p.Publish != tc.first || !slices.Equal(p.PublishMore, tc.more) || strings.Contains(string(b), "PublishMore") != tc.stored {
			t.Errorf("%q: plan %s, %v", tc.publish, b, err)
		}
	}
}
