//go:build unix

package cli

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func TestMonitorLease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "20261212-120000")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if running, err := startMonitor(path, false); err != nil || running {
		t.Fatalf("pending: running=%v err=%v", running, err)
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if running, err := startMonitor(path, true); err != nil || !running {
		t.Fatalf("locked: running=%v err=%v", running, err)
	}
}

// Status and reconcile probe plans. A probe must not pass for a running monitor, least of all to a
// start, which would leave the workload without one.
func TestMonitorProbeIsNotAMonitor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "20261212-120000")
	probe, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	if err := syscall.Flock(int(probe.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if running, err := startMonitor(path, false); err != nil || running {
		t.Fatalf("beside another probe: running=%v err=%v", running, err)
	}
	old := monitorExe
	t.Cleanup(func() { monitorExe = old })
	started := false
	monitorExe = func() (string, error) { started = true; return exec.LookPath("true") }
	done := make(chan error)
	go func() {
		_, err := startMonitor(path, true)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("start gave up during a probe: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || !started {
		t.Fatalf("start after the probe: started=%v err=%v", started, err)
	}
}

// Two starts that both meet a probe must not keep each other out once it ends, and only one may start
// a monitor.
func TestConcurrentStartsDuringProbe(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "20261212-120000")
	probe, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	if err := syscall.Flock(int(probe.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	// The stub monitor keeps the inherited lock until the test ends it, for about a minute at most.
	stub := filepath.Join(dir, "monitor")
	script := "#!/bin/sh\ni=0\nwhile [ $i -lt 6000 ] && [ ! -e \"$SORTIE_TEST_MONITOR_END\" ]; do sleep 0.01; i=$((i+1)); done\n"
	if err := os.WriteFile(stub, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	end := filepath.Join(dir, "end")
	t.Setenv("SORTIE_TEST_MONITOR_END", end)
	oldExe, oldPause := monitorExe, monitorPause
	var monitors atomic.Int32
	monitorExe = func() (string, error) { monitors.Add(1); return stub, nil }
	// Each start stops in its pause until resumed, so one runs while the other waits.
	paused, resume, quit := make(chan struct{}, 2), make(chan struct{}), make(chan struct{})
	monitorPause = func() {
		paused <- struct{}{}
		select {
		case <-resume:
		case <-quit:
			runtime.Goexit()
		}
	}
	type result struct {
		running bool
		err     error
	}
	results := make(chan result, 2)
	var starts sync.WaitGroup
	for range 2 {
		starts.Go(func() {
			running, err := startMonitor(path, true)
			results <- result{running, err}
		})
	}
	t.Cleanup(func() {
		close(quit)
		starts.Wait()
		monitorExe, monitorPause = oldExe, oldPause
		if err := os.WriteFile(end, nil, 0600); err != nil {
			t.Error(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close()
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil { // until the stub exits
			t.Error(err)
		}
	})
	<-paused
	<-paused
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		resume <- struct{}{}
		select {
		case r := <-results:
			if r.err != nil || !r.running {
				t.Errorf("start %d: running=%v err=%v", i+1, r.running, r.err)
			}
		case <-paused:
			t.Fatalf("start %d paused again after the probe ended: the other start kept it out", i+1)
		}
	}
	starts.Wait()
	if n := monitors.Load(); n != 1 {
		t.Errorf("%d monitors, want 1", n)
	}
}

func TestMonitorInterruptionPreservesRetryBudget(t *testing.T) {
	f := newFixture(t)
	f.s.Profile, f.s.Base, f.s.Workdir, f.s.Keep = "custom", "", "", true
	if err := f.app.Store.Save(f.s); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	launch := "#!/bin/sh\nprintf '.\\n' >> attempts\nprintf '7\\n' > exit-code\n"
	if err := os.WriteFile(filepath.Join(f.remoteD, "launch.sh"), []byte(launch), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.app.Store.Dir, "supervisor", f.s.ID)
	plan := monitorPlan{Created: f.s.Created, Retries: 2}
	if err := writeMonitorJSON(path, plan); err != nil {
		t.Fatal(err)
	}
	matches := func() bool { _, err := os.Stat(path); return err == nil }
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sleeps := 0
	f.app.Sleep = func(ctx context.Context, _ time.Duration) error {
		sleeps++
		if sleeps == 2 {
			cancel()
		}
		return ctx.Err()
	}
	if status := runMonitor(ctx, f.app, f.s.ID, path, plan, matches); status != 1 || !matches() {
		t.Fatalf("interrupted monitor = %d, pending = %v", status, matches())
	}
	attempts := filepath.Join(f.remoteD, "attempts")
	if b, err := os.ReadFile(attempts); err != nil || string(b) != ".\n" {
		t.Fatalf("attempts before recovery = %q, %v", b, err)
	}
	f.app.Sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	if status := runMonitor(t.Context(), f.app, f.s.ID, path, plan, matches); status != 0 || matches() {
		t.Fatalf("resumed monitor = %d, pending = %v", status, matches())
	}
	if b, err := os.ReadFile(attempts); err != nil || string(b) != ".\n.\n" {
		t.Fatalf("attempts after recovery = %q, %v", b, err)
	}
}

func TestSupervisorLinuxStartupOptIn(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses the systemd user registration")
	}
	home := t.TempDir()
	config := filepath.Join(home, "config")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", config)
	log := filepath.Join(home, "systemctl-args")
	t.Setenv("SORTIE_TEST_SYSTEMCTL_LOG", log)
	stub := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$SORTIE_TEST_SYSTEMCTL_LOG\"\n"
	if err := os.WriteFile(filepath.Join(home, "systemctl"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", home+string(os.PathListSeparator)+os.Getenv("PATH"))
	a := &App{Store: session.Store{Dir: filepath.Join(home, "state", "sortie")}}
	path := filepath.Join(config, "systemd", "user", startupUnit)
	if err := a.monitorStartup(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	unit, err := os.ReadFile(path)
	if err != nil || !strings.HasPrefix(string(unit), startupHeader("linux")) {
		t.Fatalf("startup unit: %q, %v", unit, err)
	}
	// The service manager's own PATH lacks directories such as ~/.local/bin, so the unit names the caller's.
	if want := "\nEnvironment=\"PATH=" + os.Getenv("PATH") + "\"\n"; !strings.Contains(string(unit), want) {
		t.Fatalf("startup unit lacks %q: %s", want, unit)
	}
	// Enabling again records a changed PATH, also in a unit of an older version, which had none.
	if err := os.WriteFile(path, startupPath.ReplaceAll(unit, nil), 0600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"", "/new/bin:"} {
		t.Setenv("PATH", dir+os.Getenv("PATH"))
		if err := a.monitorStartup(t.Context(), true); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(path); err != nil || !strings.Contains(string(b), "\nEnvironment=\"PATH="+os.Getenv("PATH")+"\"\n") {
			t.Fatalf("unit with an old PATH: %s, %v", b, err)
		}
	}
	other := &App{Store: session.Store{Dir: filepath.Join(home, "other", "sortie")}}
	if err := other.monitorStartup(t.Context(), true); err == nil {
		t.Fatal("changed the state directory of an enabled unit")
	}
	if err := a.monitorStartup(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("startup unit should be removed: %v", err)
	}
	want := strings.Repeat("--user enable "+startupUnit+"\n", 3) + "--user disable " + startupUnit + "\n"
	if b, err := os.ReadFile(log); err != nil || string(b) != want {
		t.Fatalf("systemctl calls: %q, %v", b, err)
	}
	if err := os.WriteFile(path, []byte("user service"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.monitorStartup(t.Context(), false); err == nil {
		t.Fatal("disabled an unrelated service")
	}
}

func TestMonitorReusesConnectionAndChannel(t *testing.T) {
	f := newFixture(t)
	if err := os.Remove(filepath.Join(f.remoteD, "exit-code")); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pollsFile := filepath.Join(f.remoteD, "polls")
	stub := "#!/bin/sh\nc='" + pollsFile + "'\nn=0\n[ -f \"$c\" ] && n=$(cat \"$c\")\nn=$((n+1))\necho \"$n\" > \"$c\"\nif [ \"$n\" -lt 3 ]; then exit 0; fi\necho 0 > '" + filepath.Join(f.remoteD, "exit-code") + "'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	path := filepath.Join(f.app.Store.Dir, "supervisor", f.s.ID)
	plan := monitorPlan{Created: f.s.Created}
	if err := writeMonitorJSON(path, plan); err != nil {
		t.Fatal(err)
	}
	matches := func() bool { _, err := os.Stat(path); return err == nil }
	sleeps := 0
	f.app.Sleep = func(ctx context.Context, _ time.Duration) error {
		sleeps++
		return ctx.Err()
	}
	beforeConns := f.srv.Conns()
	beforeCmds := len(f.srv.Commands())
	if status := runMonitor(t.Context(), f.app, f.s.ID, path, plan, matches); status != 0 || sleeps != 2 {
		t.Fatalf("monitor = %d after %d sleeps, want 0 after 2", status, sleeps)
	}
	if got := f.srv.Conns() - beforeConns; got != 1 {
		t.Errorf("connections = %d, want 1", got)
	}
	if got := len(f.srv.Commands()) - beforeCmds; got != 1 {
		t.Errorf("commands = %d, want 1", got)
	}
}

func TestMonitorSharesConnectionWithPublishedPorts(t *testing.T) {
	f := newFixture(t)
	if err := os.Remove(filepath.Join(f.remoteD, "exit-code")); err != nil {
		t.Fatal(err)
	}
	service, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	_, remotePort, _ := net.SplitHostPort(service.Addr().String())
	go func() {
		for {
			c, err := service.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = c.Write([]byte("ok"))
			}()
		}
	}()
	freePort := func() string {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		_, p, _ := net.SplitHostPort(l.Addr().String())
		l.Close()
		return p
	}
	p1, p2 := freePort(), freePort()
	dir := t.TempDir()
	pollsFile := filepath.Join(f.remoteD, "polls")
	stub := "#!/bin/sh\nc='" + pollsFile + "'\nn=0\n[ -f \"$c\" ] && n=$(cat \"$c\")\nn=$((n+1))\necho \"$n\" > \"$c\"\nif [ \"$n\" -lt 3 ]; then exit 0; fi\necho 0 > '" + filepath.Join(f.remoteD, "exit-code") + "'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	path := filepath.Join(f.app.Store.Dir, "supervisor", f.s.ID)
	plan := monitorPlan{Created: f.s.Created, Publish: p1 + ":" + remotePort, PublishMore: []string{p2 + ":" + remotePort}}
	if err := writeMonitorJSON(path, plan); err != nil {
		t.Fatal(err)
	}
	matches := func() bool { _, err := os.Stat(path); return err == nil }
	portChecked := false
	f.app.Sleep = func(ctx context.Context, _ time.Duration) error {
		if !portChecked {
			portChecked = true
			for _, p := range []string{p1, p2} {
				deadline := time.Now().Add(5 * time.Second)
				for {
					c, derr := net.DialTimeout("tcp4", "127.0.0.1:"+p, 200*time.Millisecond)
					if derr == nil {
						buf := make([]byte, 2)
						_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
						_, rerr := c.Read(buf)
						c.Close()
						if rerr == nil && string(buf) == "ok" {
							break
						}
					}
					if time.Now().After(deadline) {
						t.Errorf("forwarded port %s did not answer", p)
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
		}
		return ctx.Err()
	}
	before := f.srv.Conns()
	if status := runMonitor(t.Context(), f.app, f.s.ID, path, plan, matches); status != 0 {
		t.Fatalf("monitor = %d, want 0", status)
	}
	if got := f.srv.Conns() - before; got != 1 {
		t.Errorf("connections = %d, want 1", got)
	}
}
