package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/session"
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
			feed.set(agent, backend.Finished)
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
	if want := "worker running\nworker finished\n"; out.String() != want {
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
