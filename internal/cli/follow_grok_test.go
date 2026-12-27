package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/retry"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/vm"
)

// stubFeed stands in for the update stream.
type stubFeed struct {
	mu      sync.Mutex
	states  map[string]backend.Status // nil while the stream is down
	changed func(string, backend.Status)
	started int
}

func (f *stubFeed) States() (map[string]backend.Status, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.states, f.states != nil
}

func (f *stubFeed) set(agent string, st backend.Status) {
	f.mu.Lock()
	f.states = map[string]backend.Status{agent: st}
	f.mu.Unlock()
	f.changed(agent, st)
}

func swapFeed(t *testing.T, f *stubFeed) {
	t.Helper()
	old := followGrok
	t.Cleanup(func() { followGrok = old })
	followGrok = func(_ context.Context, _ func(context.Context) (map[string]backend.Status, error), changed func(string, backend.Status)) grokFeed {
		f.changed = changed
		f.started++
		return f
	}
}

func swapStates(t *testing.T, states func(context.Context) (map[string]backend.Status, error)) {
	t.Helper()
	old := grokAgentStates
	t.Cleanup(func() { grokAgentStates = old })
	grokAgentStates = states
}

func TestListWatchFollowsGrok(t *testing.T) {
	const agent = "bc-1"
	stop := errors.New("enough")
	feed := &stubFeed{states: map[string]backend.Status{agent: backend.Running}}
	swapFeed(t, feed)
	swapStates(t, func(context.Context) (map[string]backend.Status, error) {
		t.Error("listed the account although the stream is up")
		return nil, nil
	})
	out := &bytes.Buffer{}
	a := &App{Store: session.Store{Dir: t.TempDir()}, Out: out, Err: &bytes.Buffer{}}
	if err := a.Store.Save(&session.Session{ID: "20261225-120000", Name: "worker", Backend: "grok", Profile: "shell", Agent: agent}); err != nil {
		t.Fatal(err)
	}
	sleeps := []time.Duration{}
	a.Sleep = func(ctx context.Context, d time.Duration) error {
		sleeps = append(sleeps, d)
		switch len(sleeps) {
		case 1: // the change ends this pause
			feed.set(agent, backend.Stopped)
			<-ctx.Done()
			return ctx.Err()
		case 2:
			return nil
		}
		return stop
	}
	if err := a.list(t.Context(), "ls", "--watch", "--format", "{{.Name}} {{.Machine}}"); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	if want := "worker running\nworker stopped\n"; out.String() != want {
		t.Errorf("listed %q, want %q", out, want)
	}
	if want := []time.Duration{5 * time.Second, time.Second, 5 * time.Second}; !slices.Equal(sleeps, want) || feed.started != 1 {
		t.Errorf("paused %v, want %v; %d streams", sleeps, want, feed.started)
	}
}

// ls lists the account itself while the stream is down, and opens none without a Grok session or --watch.
func TestListFallsBackWithoutStream(t *testing.T) {
	stop := errors.New("enough")
	for _, tc := range []struct {
		backend       string
		watch         bool
		streams, list int
	}{{"grok", true, 1, 1}, {"grok", false, 0, 1}, {"agy", true, 0, 0}} {
		feed, lists := &stubFeed{}, 0
		swapFeed(t, feed)
		swapStates(t, func(context.Context) (map[string]backend.Status, error) {
			lists++
			return map[string]backend.Status{"h0": backend.Running, "h1": backend.Failed}, nil
		})
		out := &bytes.Buffer{}
		a := &App{Store: session.Store{Dir: t.TempDir()}, Out: out, Err: &bytes.Buffer{}, Sleep: func(context.Context, time.Duration) error { return stop }}
		for i := range 2 {
			if err := a.Store.Save(&session.Session{ID: fmt.Sprintf("20261225-12000%d", i), Backend: tc.backend, Profile: "shell", Agent: fmt.Sprintf("h%d", i)}); err != nil {
				t.Fatal(err)
			}
		}
		args := []string{"--format", "{{.Machine}}"}
		if tc.watch {
			args = append(args, "--watch")
		}
		if err := a.list(t.Context(), "ls", args...); err != nil && !errors.Is(err, stop) {
			t.Fatal(err)
		}
		if feed.started != tc.streams || lists != tc.list {
			t.Errorf("%+v: %d streams, %d lists", tc, feed.started, lists)
		}
		if tc.list > 0 && (!strings.Contains(out.String(), "running") || !strings.Contains(out.String(), "failed")) {
			t.Errorf("%+v: listed %q", tc, out)
		}
	}
}

// keepalive reopens a turn soon after it ended. The polls stay, and an agent that ends every turn at once
// is left to them.
func TestKeepaliveFollowsGrok(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // without a login each resume warns, which shows whom keepalive polled
	stop := errors.New("enough")
	feed := &stubFeed{}
	swapFeed(t, feed)
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	errb := &bytes.Buffer{}
	a := &App{Store: session.Store{Dir: t.TempDir()}, Out: &bytes.Buffer{}, Err: errb, Now: func() time.Time { return now }}
	ids := []string{"20261225-120000", "20261225-120001"}
	for i, id := range ids {
		if err := a.Store.Save(&session.Session{ID: id, Backend: "grok", Profile: "shell", Agent: fmt.Sprintf("bc-%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	var pauses []time.Duration
	ends := func(ctx context.Context, agent string, st backend.Status) error {
		now = now.Add(10 * time.Second)
		feed.changed(agent, st)
		<-ctx.Done()
		return ctx.Err()
	}
	a.Sleep = func(ctx context.Context, d time.Duration) error {
		pauses = append(pauses, d)
		if d == endedGrace {
			return nil
		}
		fmt.Fprintln(errb, "pause")
		switch len(pauses) {
		case 1:
			feed.changed("bc-other", backend.Finished) // not ours
			feed.changed("bc-0", backend.Running)
			return ends(ctx, "bc-1", backend.Finished)
		case 3: // again, too soon
			return ends(ctx, "bc-1", backend.Finished)
		case 5: // the interval ends
			return nil
		}
		return stop
	}
	if err := a.keepalive(t.Context(), ids); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	log := regexp.MustCompile(`warning: 20261225-12000(\d): keepalive failed.*`).ReplaceAllString(errb.String(), "$1")
	if want := "0\n1\npause\n1\npause\npause\n0\n1\npause\n"; log != want {
		t.Errorf("polled %q, want %q", log, want)
	}
	if want := []time.Duration{10 * time.Minute, endedGrace, 10*time.Minute - 10*time.Second, endedGrace, 10*time.Minute - 20*time.Second, 10 * time.Minute}; !slices.Equal(pauses, want) {
		t.Errorf("paused %v, want %v", pauses, want)
	}
}

func TestKeepaliveNoTurn(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	stop := errors.New("enough")
	feed := &stubFeed{}
	swapFeed(t, feed)
	errb := &bytes.Buffer{}
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	a := &App{Store: session.Store{Dir: t.TempDir()}, Out: &bytes.Buffer{}, Err: errb, Now: func() time.Time { return now }}
	const id = "20261225-120000"
	if err := a.Store.Save(&session.Session{ID: id, Backend: "grok", Profile: "shell", Agent: "bc-0"}); err != nil {
		t.Fatal(err)
	}
	var pauses []time.Duration
	a.Sleep = func(_ context.Context, d time.Duration) error {
		pauses = append(pauses, d)
		return stop
	}
	if err := a.keepalive(t.Context(), []string{"--no-turn", id}); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	if feed.started != 0 {
		t.Errorf("started %d update streams for --no-turn, want 0", feed.started)
	}
	if !strings.Contains(errb.String(), "only keeps VMs awake while this sortie process stays running") {
		t.Errorf("expected --no-turn process-stay-up warning, got %q", errb.String())
	}
	if !strings.Contains(errb.String(), "wake agent bc-0") {
		t.Errorf("expected wake call error, got %q", errb.String())
	}
	if !slices.Equal(pauses, []time.Duration{5 * time.Minute}) {
		t.Errorf("default --no-turn interval = %v, want [5m0s]", pauses)
	}
	pauses = nil
	if err := a.keepalive(t.Context(), []string{"--no-turn", "--interval", "2m", id}); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	if !slices.Equal(pauses, []time.Duration{2 * time.Minute}) {
		t.Errorf("explicit --no-turn interval = %v, want [2m0s]", pauses)
	}
}

type fakeWakeBackend struct {
	failingBackend
	wake func(context.Context, *session.Session) error
}

func (f fakeWakeBackend) Wake(ctx context.Context, s *session.Session) error {
	return f.wake(ctx, s)
}

func TestDialVMAutoWakesGrokSession(t *testing.T) {
	f := newFixture(t)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var online atomic.Bool
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if !online.Load() {
				_ = c.Close()
				continue
			}
			go func(client net.Conn) {
				defer client.Close()
				up, err := net.DialTimeout("tcp4", f.srv.Addr, time.Second)
				if err != nil {
					return
				}
				defer up.Close()
				var wg sync.WaitGroup
				wg.Go(func() {
					buf := make([]byte, 32<<10)
					for {
						n, err := client.Read(buf)
						if n > 0 {
							_, _ = up.Write(buf[:n])
						}
						if err != nil {
							_ = up.Close()
							return
						}
					}
				})
				buf := make([]byte, 32<<10)
				for {
					n, err := up.Read(buf)
					if n > 0 {
						_, _ = client.Write(buf[:n])
					}
					if err != nil {
						_ = client.Close()
						break
					}
				}
				wg.Wait()
			}(c)
		}
	}()
	oldRetry := vm.DialRetry
	vm.DialRetry = retry.Policy{Attempts: 1, Base: time.Millisecond, Max: time.Millisecond}
	t.Cleanup(func() { vm.DialRetry = oldRetry })

	var wakes atomic.Int32
	oldWake := wakeBackendFor
	wakeBackendFor = func(s *session.Session) (backend.Backend, error) {
		if s.Backend == "grok" {
			return fakeWakeBackend{wake: func(context.Context, *session.Session) error {
				wakes.Add(1)
				online.Store(true)
				return nil
			}}, nil
		}
		return oldWake(s)
	}
	t.Cleanup(func() { wakeBackendFor = oldWake })

	f.s.Addr = ln.Addr().String()
	host, port, err := net.SplitHostPort(f.s.Addr)
	if err != nil {
		t.Fatal(err)
	}
	kh := filepath.Join(os.Getenv("HOME"), ".ssh", "known_hosts")
	khData, err := os.ReadFile(kh)
	if err != nil {
		t.Fatal(err)
	}
	_, keyData, _ := strings.Cut(strings.TrimSpace(string(khData)), " ")
	if err := os.WriteFile(kh, []byte("["+host+"]:"+port+" "+keyData+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.s.HostKey = ""
	f.s.Backend = "grok"
	f.s.Agent = "bc-wake"
	var errb bytes.Buffer
	f.app.Err = &errb
	v, err := f.app.dialVM(t.Context(), f.s)
	if err != nil {
		t.Fatalf("dialVM grok with auto-wake: %v", err)
	}
	v.Close()
	if got := wakes.Load(); got != 1 {
		t.Fatalf("wake calls = %d, want 1", got)
	}
	if !strings.Contains(errb.String(), "woke Grok VM "+f.s.ID) {
		t.Fatalf("expected wake log message, got %q", errb.String())
	}

	// Non-grok ssh sessions never invoke Wake.
	online.Store(false)
	wakes.Store(0)
	f.s.Backend = "ssh"
	f.s.Agent = ""
	if _, err := f.app.dialVM(t.Context(), f.s); err == nil {
		t.Fatal("expected offline ssh session dial to fail")
	}
	if got := wakes.Load(); got != 0 {
		t.Fatalf("ssh session invoked Wake %d times, want 0", got)
	}
}

func TestRunNoHoldValidationAndLifecycle(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var usage usageError
	if _, err := parseRunFlags([]string{"--backend=ssh", "--host=127.0.0.1:22", "--no-hold", "shell"}); !errors.As(err, &usage) {
		t.Fatalf("--no-hold on ssh = %v, want usageError", err)
	}
	store := session.Store{Dir: t.TempDir()}
	if err := store.Save(&session.Session{ID: "20261225-130000", Backend: "ssh", Profile: "shell", NoHold: true}); err == nil {
		t.Fatal("expected Save to reject no_hold on non-grok backend")
	}
	noHold := &session.Session{ID: "20261225-130001", Backend: "grok", Profile: "shell", Agent: "bc-nh", NoHold: true}
	if err := store.Save(noHold); err != nil {
		t.Fatal(err)
	}
	if canResume(noHold) {
		t.Fatal("canResume(noHold) = true, want false")
	}

	stop := errors.New("enough")
	feed := &stubFeed{}
	swapFeed(t, feed)
	now := time.Date(2026, 12, 25, 13, 0, 0, 0, time.UTC)
	var errb bytes.Buffer
	a := &App{Store: store, Out: &bytes.Buffer{}, Err: &errb, Now: func() time.Time { return now }}
	var pauses []time.Duration
	a.Sleep = func(_ context.Context, d time.Duration) error {
		pauses = append(pauses, d)
		return stop
	}
	if err := a.keepalive(t.Context(), []string{noHold.ID}); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	if feed.started != 0 {
		t.Fatalf("started %d update streams for no-hold keepalive, want 0", feed.started)
	}
	if !strings.Contains(errb.String(), "only keeps VMs awake while this sortie process stays running") {
		t.Fatalf("expected --no-turn process-stay-up warning for no-hold session, got %q", errb.String())
	}
	if !strings.Contains(errb.String(), "wake agent bc-nh") {
		t.Fatalf("expected wake call error for no-hold session, got %q", errb.String())
	}
	if !slices.Equal(pauses, []time.Duration{5 * time.Minute}) {
		t.Fatalf("default no-hold keepalive interval = %v, want [5m0s]", pauses)
	}
}

// foundBackend is a cloud whose Provision finds the VM of an agent that runs already.
type foundBackend struct {
	failingBackend
	provision func(*session.Session, backend.Env) error
}

// ownBackend is a machine without a cloud agent.
type ownBackend struct{ failingBackend }

func (ownBackend) Cloud() bool { return false }

func (b foundBackend) Provision(_ context.Context, s *session.Session, env backend.Env) error {
	return b.provision(s, env)
}

// An external provider may answer Provision with a second machine.
func TestRecoverLeavesProvidersAlone(t *testing.T) {
	noGhStub(t)
	old := recoverBackend
	t.Cleanup(func() { recoverBackend = old })
	recoverBackend = func(*session.Session) (backend.Backend, error) { return ownBackend{}, nil }
	a := &App{Store: session.Store{Dir: t.TempDir()}, Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}
	if err := a.Store.Save(&session.Session{ID: "20261225-120000", Backend: "provider", Provider: "fake", Profile: "shell", Agent: "vm-1"}); err != nil {
		t.Fatal(err)
	}
	if err := a.recoverRun(t.Context(), []string{"20261225-120000"}); err == nil || !strings.Contains(err.Error(), "no log for shell sessions") {
		t.Errorf("recover = %v", err)
	}
}

func TestRecoverInterruptedLaunch(t *testing.T) {
	const topic = "sortie-0123456789abcdef0123456789abcdef"
	lost := errors.New("agent bc-1 is stopped before its VM came up")
	for _, tc := range []struct {
		name, profile string
		err           error // of the first try
		unreachable   bool  // the first connection fails
		journal       operationPhase
	}{
		{"shell", "shell", nil, false, ""},
		{"workload", "bench", nil, false, opSetup},
		{"no VM", "shell", lost, false, opRequested},
		{"connection lost", "shell", nil, true, opSetup},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			// A cloud session's address is on tailcat, which the fixture does not serve.
			s := &session.Session{ID: "20261225-120000", Backend: "provider", Provider: "fake", Profile: tc.profile, Rendezvous: backend.RendezvousTailcat, Created: time.Now().UTC()}
			op, err := f.app.claimProvision(s)
			if err != nil {
				t.Fatal(err)
			}
			s.Agent, s.Topic = "bc-1", topic
			if err := errors.Join(op.mark(s, opRequested), f.app.Store.Save(s)); err != nil {
				t.Fatal(err)
			}
			old, tries := recoverBackend, 0
			t.Cleanup(func() { recoverBackend = old })
			recoverBackend = func(*session.Session) (backend.Backend, error) {
				return foundBackend{provision: func(s *session.Session, env backend.Env) error {
					tries++
					if s.Agent != "bc-1" || s.Topic != topic || env.Rendezvous == nil || env.Persist == nil {
						t.Errorf("provisioned %+v with %+v", s, env)
					}
					if tc.err != nil {
						return tc.err
					}
					s.Transport, s.Addr, s.User, s.Topic = session.TransportSSH, f.srv.Addr, "tester", ""
					if tc.unreachable {
						s.User = "" // the fixture's server refuses it
						s.Addr = "127.0.0.1:1"
					}
					return nil
				}}, nil
			}
			if err := f.run("recover", s.ID); err == nil || !strings.Contains(err.Error(), "still launching") {
				t.Errorf("recover beside a running launch: %v", err)
			}
			op.unlock() // the launcher was killed
			if err := f.run("journal", s.ID); err != nil || !strings.Contains(f.out.String(), "sortie recover "+s.ID) {
				t.Errorf("journal: %s %v", f.out, err)
			}
			if tc.unreachable {
				f.app.Sleep = func(context.Context, time.Duration) error { return nil }
			}
			err = f.run("-o", "json", "recover", s.ID)
			if failed := tc.err != nil || tc.unreachable; (err != nil) != failed || tc.err != nil && !errors.Is(err, tc.err) {
				t.Fatalf("recover: %v\n%s", err, f.err)
			}
			if err == nil && !strings.Contains(f.out.String(), `"connected":"`+s.ID+`"`) {
				t.Errorf("printed %s", f.out)
			}
			if tc.profile == "bench" && !strings.Contains(f.err.String(), "ended before it started profile bench") {
				t.Errorf("did not say that the workload is missing: %s", f.err)
			}
			r, err := readOperation(filepath.Join(f.app.journalDir(), s.ID+".json"), s.ID)
			if err != nil || r.Phase != tc.journal {
				t.Errorf("journal phase %q, %v, want %q", r.Phase, err, tc.journal)
			}
			marker := filepath.Join(filepath.Dir(filepath.Dir(f.remoteD)), filepath.Base(backend.ConnectedFile))
			if _, err := os.Stat(marker); (err == nil) != (tc.err == nil && !tc.unreachable) {
				t.Errorf("connected marker: %v", err)
			}
			saved, err := f.app.Store.Load(s.ID)
			if err != nil || (saved.Addr != "") != (tc.err == nil) {
				t.Fatalf("session %+v, %v", saved, err)
			}
			if !tc.unreachable {
				return
			}
			// The address is known now, so a second try only connects.
			saved.Addr, saved.User = f.srv.Addr, "tester"
			f.app.Sleep = nil // a stub would end the connection's keepalive at once
			if err := f.app.Store.Save(saved); err != nil {
				t.Fatal(err)
			}
			if err := f.run("recover", s.ID); err != nil || tries != 1 {
				t.Errorf("second try: %v after %d searches", err, tries)
			}
			if r, err := readOperation(filepath.Join(f.app.journalDir(), s.ID+".json"), s.ID); err != nil || r.Phase != "" {
				t.Errorf("journal phase %q, %v after the second try", r.Phase, err)
			}
		})
	}
}

type fakePauseWakeBackend struct {
	failingBackend
	resume func(context.Context, *session.Session) (bool, error)
	pause  func(context.Context, *session.Session) error
	wake   func(context.Context, *session.Session) error
}

func (f fakePauseWakeBackend) Resume(ctx context.Context, s *session.Session) (bool, error) {
	if f.resume == nil {
		return false, nil
	}
	return f.resume(ctx, s)
}

func (f fakePauseWakeBackend) Pause(ctx context.Context, s *session.Session) error {
	return f.pause(ctx, s)
}

func (f fakePauseWakeBackend) Wake(ctx context.Context, s *session.Session) error {
	return f.wake(ctx, s)
}

func TestResumeAgentSkipsNoHold(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // no grok login: any real Resume attempt would warn
	errb := &bytes.Buffer{}
	a := &App{Out: &bytes.Buffer{}, Err: errb}
	noHold := &session.Session{ID: "20261225-130001", Backend: "grok", Profile: "shell", Agent: "bc-nh", NoHold: true}
	if a.resumeAgent(t.Context(), noHold, false) {
		t.Fatal("resumeAgent(noHold) = true, want false")
	}
	if errb.Len() != 0 {
		t.Fatalf("resumeAgent(noHold) wrote %q, want silence (no RPC)", errb.String())
	}
}

func TestPauseCommandSetsNoHoldAndKeepaliveNoTurnPause(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := session.Store{Dir: t.TempDir()}
	const id = "20261225-130010"
	if err := store.Save(&session.Session{ID: id, Backend: "grok", Profile: "shell", Agent: "bc-p1"}); err != nil {
		t.Fatal(err)
	}
	var pauses, wakes atomic.Int32
	oldWake := wakeBackendFor
	wakeBackendFor = func(s *session.Session) (backend.Backend, error) {
		if s.Backend == "grok" {
			return fakePauseWakeBackend{
				pause: func(context.Context, *session.Session) error { pauses.Add(1); return nil },
				wake:  func(context.Context, *session.Session) error { wakes.Add(1); return nil },
			}, nil
		}
		return oldWake(s)
	}
	t.Cleanup(func() { wakeBackendFor = oldWake })

	// --pause without --no-turn is a usage error.
	now := time.Date(2026, 12, 25, 13, 0, 0, 0, time.UTC)
	a := &App{Store: store, Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Now: func() time.Time { return now }}
	var usage usageError
	if err := a.keepalive(t.Context(), []string{"--pause", id}); !errors.As(err, &usage) {
		t.Fatalf("keepalive --pause without --no-turn = %v, want usageError", err)
	}

	// Direct pause control marks no_hold=true and calls Pause.
	s, err := store.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.control(t.Context(), s, "pause"); err != nil {
		t.Fatalf("control pause: %v", err)
	}
	if got := pauses.Load(); got != 1 {
		t.Fatalf("pause calls = %d, want 1", got)
	}
	saved, err := store.Load(id)
	if err != nil || !saved.NoHold {
		t.Fatalf("saved session after pause = %+v, %v; want NoHold=true", saved, err)
	}

	// Reset NoHold and verify keepalive --no-turn --pause pauses then wakes on 5m interval.
	saved.NoHold = false
	if err := store.Save(saved); err != nil {
		t.Fatal(err)
	}
	pauses.Store(0)
	wakes.Store(0)
	stop := errors.New("enough")
	var sleeps []time.Duration
	a.Sleep = func(_ context.Context, d time.Duration) error {
		sleeps = append(sleeps, d)
		return stop
	}
	if err := a.keepalive(t.Context(), []string{"--no-turn", "--pause", id}); !errors.Is(err, stop) {
		t.Fatalf("keepalive --no-turn --pause = %v", err)
	}
	if pauses.Load() != 1 || wakes.Load() != 1 {
		t.Fatalf("pauses=%d wakes=%d, want 1, 1", pauses.Load(), wakes.Load())
	}
	if !slices.Equal(sleeps, []time.Duration{5 * time.Minute}) {
		t.Fatalf("sleeps = %v, want [5m0s]", sleeps)
	}
	saved, err = store.Load(id)
	if err != nil || !saved.NoHold {
		t.Fatalf("saved session after keepalive --pause = %+v, %v; want NoHold=true", saved, err)
	}
}

func TestEndedTurnsBackoffAndExhaustion(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	s := &session.Session{ID: "20261225-130020", Backend: "grok", Agent: "bc-flaky"}
	targets := []*session.Session{s}
	e := &endedTurns{
		wake:    make(chan struct{}, 1),
		agents:  map[string]bool{},
		ignored: map[string]bool{},
		taken:   map[string]time.Time{},
		streaks: map[string]int{},
	}
	trigger := func(advance time.Duration) (due, exhausted []*session.Session) {
		now = now.Add(advance)
		e.agents[s.Agent] = true
		return e.take(targets, now)
	}
	// 1st end: taken immediately (streak=1, next cooldown=1m).
	due, ex := trigger(0)
	if len(due) != 1 || len(ex) != 0 {
		t.Fatalf("1st: due=%d ex=%d", len(due), len(ex))
	}
	// 30s later: within 1m cooldown, skipped.
	due, ex = trigger(30 * time.Second)
	if len(due) != 0 || len(ex) != 0 {
		t.Fatalf("within 1m: due=%d ex=%d", len(due), len(ex))
	}
	// 1m after 1st: taken (streak=2, next cooldown=2m).
	due, ex = trigger(30 * time.Second)
	if len(due) != 1 || len(ex) != 0 {
		t.Fatalf("2nd: due=%d ex=%d", len(due), len(ex))
	}
	// 1m30s after 2nd: within 2m backoff, skipped.
	due, ex = trigger(90 * time.Second)
	if len(due) != 0 || len(ex) != 0 {
		t.Fatalf("within 2m backoff: due=%d ex=%d", len(due), len(ex))
	}
	// 2m after 2nd: taken (streak=3, next cooldown=4m).
	due, ex = trigger(30 * time.Second)
	if len(due) != 1 || len(ex) != 0 {
		t.Fatalf("3rd: due=%d ex=%d", len(due), len(ex))
	}
	// 4m after 3rd: exceeds rapidTurnLimit (3) -> exhausted, ignored thereafter.
	due, ex = trigger(4 * time.Minute)
	if len(due) != 0 || len(ex) != 1 {
		t.Fatalf("4th (exhausted): due=%d ex=%d, want 0, 1", len(due), len(ex))
	}
	// Subsequent events are ignored.
	due, ex = trigger(10 * time.Minute)
	if len(due) != 0 || len(ex) != 0 {
		t.Fatalf("after ignore: due=%d ex=%d, want 0, 0", len(due), len(ex))
	}
}

func TestKeepaliveFallsBackToWakeOnDeclined(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := session.Store{Dir: t.TempDir()}
	const id = "20261225-130030"
	if err := store.Save(&session.Session{ID: id, Backend: "grok", Profile: "shell", Agent: "bc-dec"}); err != nil {
		t.Fatal(err)
	}
	feed := &stubFeed{}
	swapFeed(t, feed)
	var resumes, wakes atomic.Int32
	oldWake := wakeBackendFor
	wakeBackendFor = func(s *session.Session) (backend.Backend, error) {
		if s.Backend == "grok" {
			return fakePauseWakeBackend{
				resume: func(context.Context, *session.Session) (bool, error) {
					resumes.Add(1)
					return false, fmt.Errorf("agent %s %w", s.Agent, backend.ErrDeclined)
				},
				pause: func(context.Context, *session.Session) error { return nil },
				wake:  func(context.Context, *session.Session) error { wakes.Add(1); return nil },
			}, nil
		}
		return oldWake(s)
	}
	t.Cleanup(func() { wakeBackendFor = oldWake })

	now := time.Date(2026, 12, 25, 13, 0, 0, 0, time.UTC)
	stop := errors.New("enough")
	var sleeps []time.Duration
	errb := &bytes.Buffer{}
	a := &App{
		Store: store, Out: &bytes.Buffer{}, Err: errb,
		Now: func() time.Time { return now },
		Sleep: func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			if len(sleeps) >= 2 {
				return stop
			}
			now = now.Add(d)
			return nil
		},
	}
	if err := a.keepalive(t.Context(), []string{id}); !errors.Is(err, stop) {
		t.Fatalf("keepalive = %v, want stop", err)
	}
	// First poll hit Resume -> ErrDeclined -> immediate Wake + switch to 5m wake-only loop;
	// second poll called Wake directly without touching Resume again.
	if resumes.Load() != 1 {
		t.Fatalf("resumes = %d, want 1", resumes.Load())
	}
	if wakes.Load() != 2 {
		t.Fatalf("wakes = %d, want 2 (1 immediate on fallback + 1 on 5m poll)", wakes.Load())
	}
	if !slices.Equal(sleeps, []time.Duration{5 * time.Minute, 5 * time.Minute}) {
		t.Fatalf("sleeps = %v, want [5m 5m]", sleeps)
	}
	if !strings.Contains(errb.String(), "switching keepalive to zero-token machine reads") {
		t.Fatalf("missing fallback warning in %q", errb.String())
	}
}

func TestNoHoldConfigEnvHoldOverrideAndCompose(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv("SORTIE_NO_HOLD", "")
	if err := os.MkdirAll(filepath.Join(cfgDir, "sortie"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(cfgDir, "sortie", "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("defaults:\n  backend: grok\n  no_hold: true\ncontexts:\n  holding:\n    no_hold: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Config default applies to grok.
	f, err := parseRunFlags([]string{"shell"})
	if err != nil || !f.noHold {
		t.Fatalf("config default no_hold: %+v, %v; want noHold=true", f, err)
	}
	// --hold overrides config default.
	f, err = parseRunFlags([]string{"--hold", "shell"})
	if err != nil || f.noHold {
		t.Fatalf("--hold override: %+v, %v; want noHold=false", f, err)
	}
	// --no-hold and --hold conflict.
	var usage usageError
	if _, err := parseRunFlags([]string{"--no-hold", "--hold", "shell"}); !errors.As(err, &usage) {
		t.Fatalf("--no-hold --hold = %v, want usageError", err)
	}
	// --hold on ssh is rejected.
	if _, err := parseRunFlags([]string{"--backend=ssh", "--host=box", "--hold", "shell"}); !errors.As(err, &usage) {
		t.Fatalf("--hold on ssh = %v, want usageError", err)
	}
	// Config no_hold does not leak onto explicit --backend=ssh.
	f, err = parseRunFlags([]string{"--backend=ssh", "--host=box", "shell"})
	if err != nil || f.noHold {
		t.Fatalf("ssh with grok config no_hold: %+v, %v", f, err)
	}
	// SORTIE_NO_HOLD=false overrides config.yaml true.
	t.Setenv("SORTIE_NO_HOLD", "false")
	f, err = parseRunFlags([]string{"shell"})
	if err != nil || f.noHold {
		t.Fatalf("SORTIE_NO_HOLD=false: %+v, %v; want noHold=false", f, err)
	}
	// Invalid SORTIE_NO_HOLD fails fast.
	t.Setenv("SORTIE_NO_HOLD", "maybe")
	if _, err := parseRunFlags([]string{"shell"}); !errors.As(err, &usage) {
		t.Fatalf("invalid SORTIE_NO_HOLD = %v, want usageError", err)
	}
	t.Setenv("SORTIE_NO_HOLD", "")

	// Compose no_hold propagates to Grok service and rejects SSH service.
	manifest := filepath.Join(t.TempDir(), "sortie.yaml")
	if err := os.WriteFile(manifest, []byte("services:\n  w:\n    backend: grok\n    profile: shell\n    no_hold: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec, err := readCompose(manifest)
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := spec.plan(fleetState{}, false)
	if err != nil || len(jobs) != 1 || !jobs[0].run.noHold {
		t.Fatalf("compose grok no_hold jobs = %+v, %v", jobs, err)
	}
	badManifest := filepath.Join(t.TempDir(), "bad.yaml")
	if err := os.WriteFile(badManifest, []byte("services:\n  w:\n    backend: ssh\n    host: box\n    profile: shell\n    no_hold: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	badSpec, err := readCompose(badManifest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := badSpec.plan(fleetState{}, false); !errors.As(err, &usage) {
		t.Fatalf("compose ssh no_hold = %v, want usageError", err)
	}
}

type fakeStatusResumeBackend struct {
	failingBackend
	status backend.Status
	resume func(context.Context, *session.Session) (bool, error)
}

func (f fakeStatusResumeBackend) Status(context.Context, *session.Session) backend.Status {
	return f.status
}

func (f fakeStatusResumeBackend) StatusErr(context.Context, *session.Session) (backend.Status, error) {
	return f.status, nil
}

func (f fakeStatusResumeBackend) Resume(ctx context.Context, s *session.Session) (bool, error) {
	if f.resume == nil {
		return false, nil
	}
	return f.resume(ctx, s)
}

// Grok reports BACKGROUND_COMPOSER_STATUS_FINISHED (IDLE) once an agent's chat turn
// ends, even while the VM is alive or wakes on SSH. ls, status, and inspect must show
// running (so --all=false and external managers do not treat live VMs as done), while
// status still triggers Resume for hold-mode sessions.
func TestGrokFinishedDisplaysAsRunning(t *testing.T) {
	store := session.Store{Dir: t.TempDir()}
	hold := &session.Session{ID: "20261227-100001", Name: "hold", Backend: "grok", Profile: "shell", Agent: "bc-hold"}
	noHold := &session.Session{ID: "20261227-100002", Name: "nohold", Backend: "grok", Profile: "shell", Agent: "bc-nohold", NoHold: true}
	stopped := &session.Session{ID: "20261227-100003", Name: "done", Backend: "grok", Profile: "shell", Agent: "bc-done"}
	if err := store.Save(hold); err != nil {
		t.Fatal(err)
	}

	var resumes atomic.Int32
	oldBackend := statusBackendFor
	statusBackendFor = func(s *session.Session) (backend.Backend, error) {
		if s.Backend == "grok" {
			st := backend.Finished
			if s.Agent == stopped.Agent {
				st = backend.Stopped
			}
			return fakeStatusResumeBackend{
				status: st,
				resume: func(context.Context, *session.Session) (bool, error) {
					resumes.Add(1)
					return true, nil
				},
			}, nil
		}
		return oldBackend(s)
	}
	t.Cleanup(func() { statusBackendFor = oldBackend })

	// Single Grok session (per-session status path): ls, ls --all=false, and -o json all report running.
	var out, errb bytes.Buffer
	a := &App{Store: store, Out: &out, Err: &errb}
	if err := a.list(t.Context(), "ls", "--all=false", "--format", "{{.Name}} {{.Machine}}"); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "hold running\n"; got != want {
		t.Fatalf("single ls --all=false = %q, want %q", got, want)
	}
	out.Reset()
	a.json = true
	if err := a.list(t.Context(), "ls"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"machine":"running"`) {
		t.Fatalf("single ls -o json = %s, want machine running", out.String())
	}
	a.json = false

	// Multi-session Grok listing path (grokAgentStates).
	if err := store.Save(noHold); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(stopped); err != nil {
		t.Fatal(err)
	}
	swapStates(t, func(context.Context) (map[string]backend.Status, error) {
		return map[string]backend.Status{
			hold.Agent:    backend.Finished,
			noHold.Agent:  backend.Finished,
			stopped.Agent: backend.Stopped,
		}, nil
	})
	out.Reset()
	if err := a.list(t.Context(), "ls", "--all=false", "--format", "{{.Name}} {{.Machine}}"); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "hold running\nnohold running\n"; got != want {
		t.Fatalf("multi ls --all=false = %q, want %q", got, want)
	}
	out.Reset()
	if err := a.list(t.Context(), "ls", "--filter", "status=stopped", "--format", "{{.Name}} {{.Machine}}"); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "done stopped\n"; got != want {
		t.Fatalf("multi ls --filter status=stopped = %q, want %q", got, want)
	}

	// inspect shows running and never calls Resume.
	res, err := a.readStatus(t.Context(), hold, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Machine != "running" || res.Resumed || resumes.Load() != 0 {
		t.Fatalf("inspect(hold) = %+v, resumes=%d; want machine=running resumed=false resumes=0", res, resumes.Load())
	}

	// status shows running AND still resumes a hold-mode Grok session whose turn ended.
	res, err = a.readStatus(t.Context(), hold, true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Machine != "running" || !res.Resumed || resumes.Load() != 1 {
		t.Fatalf("status(hold) = %+v, resumes=%d; want machine=running resumed=true resumes=1", res, resumes.Load())
	}

	// status on --no-hold shows running and skips Resume.
	res, err = a.readStatus(t.Context(), noHold, true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Machine != "running" || res.Resumed || resumes.Load() != 1 {
		t.Fatalf("status(noHold) = %+v, resumes=%d; want machine=running resumed=false resumes=1", res, resumes.Load())
	}

	// Non-Grok backends preserve backend.Finished verbatim.
	if got := displayMachineState(&session.Session{Backend: "provider"}, backend.Finished); got != backend.Finished {
		t.Fatalf("displayMachineState(provider, Finished) = %v, want finished", got)
	}
}
