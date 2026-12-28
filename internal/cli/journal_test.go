package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/session"
)

func TestJournalUnknownProvision(t *testing.T) {
	var out bytes.Buffer
	a := &App{Store: session.Store{Dir: t.TempDir()}, Out: &out, Err: io.Discard, json: true}
	s := &session.Session{ID: "1207-150000", Backend: "provider", Provider: "lab", Profile: "bench", Created: time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)}
	op, err := a.claimProvision(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.claimProvision(s); !errors.Is(err, session.ErrExists) {
		t.Fatalf("competing launch = %v", err)
	}
	if _, _, err := a.beginCleanup(s, nil); !errors.Is(err, errOperationBusy) {
		t.Fatalf("concurrent cleanup = %v", err)
	}
	err = op.mark(s, opRequested)
	op.unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := a.dispatch(t.Context(), []string{"journal", s.ID}); err != nil || !strings.Contains(out.String(), "inspect backend for an untracked resource") {
		t.Fatalf("journal = %v, %s", err, &out)
	}
	if err := a.removeOne(t.Context(), s, nil, true, &keySweep{}); err == nil || !strings.Contains(err.Error(), "before recording its handle") {
		t.Fatalf("cleanup with no handle = %v", err)
	}
	// Replay from the stored handle, even when the caller read state earlier.
	s.Agent = "handle"
	if err := a.Store.Save(s); err != nil {
		t.Fatal(err)
	}
	s.Agent = ""
	cleanup, actual, err := a.beginCleanup(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup.unlock()
	if cleanup.phase != opCleaning || actual.Agent != "handle" {
		t.Fatalf("cleanup phase = %s, handle = %q", cleanup.phase, actual.Agent)
	}
}

func TestJournalCleanupCheckpoint(t *testing.T) {
	a := &App{Store: session.Store{Dir: t.TempDir()}, Out: io.Discard, Err: io.Discard}
	s := &session.Session{ID: "1207-150000", Backend: "provider", Provider: "lab", Agent: "original", Profile: "bench"}
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	op, _, err := a.beginCleanup(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = op.mark(s, opReleased)
	op.unlock()
	if err != nil {
		t.Fatal(err)
	}
	restarted := &App{Store: a.Store, Out: io.Discard, Err: io.Discard}
	s.Agent = "different"
	if err := a.Store.Save(s); err != nil {
		t.Fatal(err)
	}
	if _, _, err := restarted.beginCleanup(s, nil); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("cleanup for a changed handle = %v", err)
	}
	s.Agent = "original"
	if err := a.Store.Save(s); err != nil {
		t.Fatal(err)
	}
	if err := restarted.removeOne(t.Context(), s, nil, false, &keySweep{}); err != nil {
		t.Fatal(err)
	}
	if a.Store.Exists(s.ID) {
		t.Fatal("session survived completed cleanup")
	}
	if _, err := os.Stat(op.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("completed journal = %v", err)
	}
}

func TestJournalInvalidRecordFailsClosed(t *testing.T) {
	a := &App{Store: session.Store{Dir: t.TempDir()}, Out: io.Discard, Err: io.Discard}
	s := &session.Session{ID: "1207-150000", Backend: "ssh", Profile: "bench"}
	op, err := a.claimProvision(s)
	if err != nil {
		t.Fatal(err)
	}
	op.unlock()
	if err := os.WriteFile(filepath.Join(a.journalDir(), s.ID+".json"), []byte(`{"id":"1207-150000","phase":"released"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.beginCleanup(s, nil); err == nil {
		t.Fatal("cleanup accepted a released checkpoint with no target")
	}
}

func TestJournalForcedDrainRequiresConsentToRelease(t *testing.T) {
	a := &App{Store: session.Store{Dir: t.TempDir()}, Out: io.Discard, Err: io.Discard}
	s := &session.Session{ID: "1207-150000", Backend: "ssh", Profile: "bench", Addr: "localhost:22", Transport: session.TransportSSH}
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	op, _, err := a.beginCleanup(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := op.confirmDrain(s, true); err != nil {
		t.Fatal(err)
	}
	err = op.mark(s, opDrained)
	op.unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := a.removeOne(t.Context(), s, nil, false, &keySweep{}); err == nil || !strings.Contains(err.Error(), "retry with sortie rm --force") {
		t.Fatalf("plain rm after forced drain = %v", err)
	}
	if err := a.removeOne(t.Context(), s, nil, true, &keySweep{}); err != nil {
		t.Fatal(err)
	}
}

// interruptedLaunch saves a session whose launcher died with the provisioning request outstanding.
func interruptedLaunch(t *testing.T, a *App, s *session.Session) {
	t.Helper()
	op, err := a.claimProvision(s)
	if err != nil {
		t.Fatal(err)
	}
	defer op.unlock()
	if err := op.mark(s, opRequested); err != nil {
		t.Fatal(err)
	}
}

// Removal of an unidentified request needs the operator to state that it left nothing behind.
func TestJournalNoResourceUnblocksRemoval(t *testing.T) {
	for _, s := range []*session.Session{
		{ID: "1207-150000", Name: "lost", Backend: "provider", Provider: "lab", Profile: "bench"},
		{ID: "1207-150000", Name: "lost", Backend: "grok", Profile: "shell", Topic: "sortie-0123456789abcdef0123456789abcdef"},
	} {
		t.Run(s.Backend, func(t *testing.T) {
			var out bytes.Buffer
			a := &App{Store: session.Store{Dir: t.TempDir()}, Out: &out, Err: io.Discard}
			interruptedLaunch(t, a, s)
			if err := a.reserveBudget(t.Context(), s); err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{{"rm", s.ID}, {"rm", "--force", s.ID}} {
				if err := a.dispatch(t.Context(), args); err == nil || !strings.Contains(err.Error(), "sortie journal --no-resource "+s.ID) || !a.Store.Exists(s.ID) {
					t.Fatalf("%v = %v, want a refusal naming the statement", args, err)
				}
			}
			for range 2 { // idempotent
				if err := a.dispatch(t.Context(), []string{"journal", "--no-resource", "lost"}); err != nil {
					t.Fatal(err)
				}
			}
			if !strings.Contains(out.String(), s.ID+"  claimed  ") {
				t.Fatalf("journal output = %q", out.String())
			}
			if err := a.dispatch(t.Context(), []string{"rm", s.ID}); err != nil || a.Store.Exists(s.ID) {
				t.Fatalf("rm after the statement = %v", err)
			}
			if err := a.reserveBudget(t.Context(), s); err != nil {
				t.Fatalf("reservation left behind: %v", err)
			}
		})
	}
}

// The statement must not turn a session with a known or running machine into a local record.
func TestJournalNoResourceRefusesKnownResource(t *testing.T) {
	a := &App{Store: session.Store{Dir: t.TempDir()}, Out: io.Discard, Err: io.Discard}
	s := &session.Session{ID: "1207-150000", Backend: "provider", Provider: "lab", Profile: "bench"}
	op, err := a.claimProvision(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := op.mark(s, opRequested); err != nil {
		t.Fatal(err)
	}
	state := func() error { return a.dispatch(t.Context(), []string{"journal", "--no-resource", s.ID}) }
	if err := state(); !errors.Is(err, errOperationBusy) {
		t.Fatalf("statement during a launch = %v", err)
	}
	op.unlock()
	s.Agent = "vm-1"
	if err := a.Store.Save(s); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := state(); err == nil || !strings.Contains(err.Error(), "no unidentified provisioning request") {
			t.Fatalf("statement about a known resource = %v", err)
		}
		if err := op.clear(); err != nil { // then with no journal at all
			t.Fatal(err)
		}
	}
	if err := a.dispatch(t.Context(), []string{"journal", "--no-resource"}); !errors.As(err, new(usageError)) {
		t.Fatalf("statement without an ID = %v", err)
	}
}

// Cloud launches save their topic before the create request, so without one no request was sent.
func TestRemoveLaunchInterruptedBeforeRequest(t *testing.T) {
	for _, name := range []string{"grok", "agy"} {
		t.Run(name, func(t *testing.T) {
			a := &App{Store: session.Store{Dir: t.TempDir()}, Out: io.Discard, Err: io.Discard}
			s := &session.Session{ID: "1207-150000", Backend: name, Profile: "shell"}
			interruptedLaunch(t, a, s)
			t.Setenv("PATH", "") // agy's release would need tmux
			if err := a.dispatch(t.Context(), []string{"rm", s.ID}); err != nil || a.Store.Exists(s.ID) {
				t.Fatalf("rm = %v", err)
			}
		})
	}
}

// An agy handle is its session ID, so an unrecorded one is still released, under --force.
func TestRemoveInterruptedAgyLaunch(t *testing.T) {
	bin := t.TempDir()
	calls := filepath.Join(bin, "calls")
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\necho \"$*\" >> \""+calls+"\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	a := &App{Store: session.Store{Dir: t.TempDir()}, Out: io.Discard, Err: io.Discard}
	s := &session.Session{ID: "1207-150000", Backend: "agy", Profile: "bench", Topic: "sortie-0123456789abcdef0123456789abcdef"}
	interruptedLaunch(t, a, s)
	for range 2 {
		if err := a.dispatch(t.Context(), []string{"rm", s.ID}); err == nil || !strings.Contains(err.Error(), "use --force") || !a.Store.Exists(s.ID) {
			t.Fatalf("plain rm = %v, want a refusal naming --force", err)
		}
	}
	if err := a.dispatch(t.Context(), []string{"rm", "--force", s.ID}); err != nil || a.Store.Exists(s.ID) {
		t.Fatalf("rm --force = %v", err)
	}
	if b, _ := os.ReadFile(calls); !strings.Contains(string(b), "kill-session -t =sortie-"+s.ID) {
		t.Fatalf("tmux calls = %q, want the agy session closed", b)
	}
}

type journalProvisionBackend struct {
	backend.Backend
	provision func(*session.Session) error
}

func (journalProvisionBackend) Cloud() bool { return true }

func (b journalProvisionBackend) Provision(_ context.Context, s *session.Session, _ backend.Env) error {
	return b.provision(s)
}

func TestJournalStartPersistsBeforeProvision(t *testing.T) {
	a := &App{Store: session.Store{Dir: t.TempDir()}, Out: io.Discard, Err: io.Discard}
	lost := errors.New("provider response lost")
	calls := 0
	b := journalProvisionBackend{provision: func(s *session.Session) error {
		calls++
		r, err := readOperation(filepath.Join(a.journalDir(), s.ID+".json"), s.ID)
		if err != nil || r.Phase != opRequested {
			t.Fatalf("checkpoint when Provision called = %s, %v", r.Phase, err)
		}
		return lost
	}}
	l := &launch{backend: b, flags: runFlags{backend: "provider", provider: "lab", profile: "bench"}}
	s, err := a.start(t.Context(), l)
	if !errors.Is(err, lost) || s == nil || !a.Store.Exists(s.ID) || calls != 1 {
		t.Fatalf("start = %v, %v, provision calls = %d", s, err, calls)
	}
}

func TestJournalCleanupBeforeSSHAddress(t *testing.T) {
	a := &App{Store: session.Store{Dir: t.TempDir()}, Out: io.Discard, Err: io.Discard}
	s := &session.Session{ID: "1207-150000", Backend: "ssh", Profile: "bench"}
	op, err := a.claimProvision(s)
	if err != nil {
		t.Fatal(err)
	}
	op.unlock()
	if err := a.removeOne(t.Context(), s, nil, false, &keySweep{}); err != nil {
		t.Fatal(err)
	}
	if a.Store.Exists(s.ID) {
		t.Fatal("session survived local cleanup")
	}
}

func TestRejectedLaunchReleasesReservation(t *testing.T) {
	a := &App{Store: session.Store{Dir: t.TempDir()}, Out: io.Discard, Err: io.Discard}
	b, err := backend.New("grok", nil)
	if err != nil {
		t.Fatal(err)
	}
	rejected := errors.New("capacity reached")
	l := &launch{backend: journalProvisionBackend{Backend: b, provision: func(s *session.Session) error {
		return &backend.ProvisionNotStarted{Err: rejected}
	}}, flags: runFlags{backend: "grok", profile: "shell"}}
	s, err := a.start(t.Context(), l)
	if !errors.Is(err, rejected) || s == nil || a.Store.Exists(s.ID) {
		t.Fatalf("rejected launch = %v, %v", s, err)
	}
	if _, err := os.Stat(filepath.Join(a.journalDir(), s.ID+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal left behind: %v", err)
	}
	if err := a.reserveBudget(t.Context(), s); err != nil {
		t.Fatalf("reservation left behind: %v", err)
	}
}

// Nothing exists before the request, so a backend that cannot release must not keep the session.
func TestRollbackBeforeRequestSkipsRelease(t *testing.T) {
	a := &App{Store: session.Store{Dir: t.TempDir()}, Out: io.Discard, Err: io.Discard}
	refused := errors.New("agy not found")
	l := &launch{backend: journalProvisionBackend{Backend: failingBackend{}, provision: func(*session.Session) error {
		return &backend.ProvisionNotStarted{Err: refused}
	}}, flags: runFlags{backend: "agy", profile: "bench"}}
	s, err := a.start(t.Context(), l)
	if !errors.Is(err, refused) || s == nil || a.Store.Exists(s.ID) {
		t.Fatalf("start = %v, %v, want the session gone", s, err)
	}
	if err := a.reserveBudget(t.Context(), s); err != nil {
		t.Fatalf("reservation left behind: %v", err)
	}
}

// A rollback that released the machine leaves only cleanup, so the plain rm it advises must finish it.
func TestRemoveAfterReleasedRollback(t *testing.T) {
	a := &App{Store: session.Store{Dir: t.TempDir()}, Out: io.Discard, Err: io.Discard}
	ledger := filepath.Join(a.Store.Dir, "budget", "ledger.json")
	timeout := errors.New("no address")
	var good []byte
	l := &launch{backend: journalProvisionBackend{Backend: &releaseSpy{}, provision: func(s *session.Session) error {
		s.Agent = "vm-1"
		var err error
		if good, err = os.ReadFile(ledger); err == nil {
			err = os.WriteFile(ledger, []byte("{"), 0o600)
		}
		return errors.Join(timeout, err)
	}}, flags: runFlags{backend: "provider", provider: "lab", profile: "bench"}}
	s, err := a.start(t.Context(), l)
	if !errors.Is(err, timeout) || !strings.Contains(err.Error(), "retry with sortie rm "+s.ID) || !a.Store.Exists(s.ID) {
		t.Fatalf("start = %v, want an incomplete cleanup", err)
	}
	if err := os.WriteFile(ledger, good, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.dispatch(t.Context(), []string{"rm", s.ID}); err != nil || a.Store.Exists(s.ID) {
		t.Fatalf("rm = %v", err)
	}
	if err := a.reserveBudget(t.Context(), s); err != nil {
		t.Fatalf("reservation left behind: %v", err)
	}
}

// A provider machine that died during setup cannot be wiped, but its release deleted it: the advised rm
// must not ask for the dead machine again.
func TestRemoveAfterRollbackOfDeadProviderMachine(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // no SSH key, so the wipe cannot connect
	a := &App{Store: session.Store{Dir: t.TempDir()}, Out: io.Discard, Err: io.Discard}
	s := &session.Session{ID: "1207-150000", Backend: "provider", Provider: "lab", Profile: "bench", Created: time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)}
	op, err := a.claimProvision(s)
	if err != nil {
		t.Fatal(err)
	}
	s.Agent, s.Transport, s.Addr, s.User = "vm-1", session.TransportSSH, "127.0.0.1:1", "tester"
	if err := errors.Join(op.mark(s, opRequested), a.Store.Save(s), op.mark(s, opSetup)); err != nil {
		t.Fatal(err)
	}
	spy := &releaseSpy{}
	err = a.rollback(op, s, &launch{backend: spy})
	op.unlock()
	if err == nil || !strings.Contains(err.Error(), "wipe session "+s.ID) || !strings.Contains(err.Error(), "retry with sortie rm "+s.ID) || !spy.called {
		t.Fatalf("rollback = %v, released %t; want the failed wipe reported after a release", err, spy.called)
	}
	if err := a.dispatch(t.Context(), []string{"rm", s.ID}); err != nil || a.Store.Exists(s.ID) {
		t.Fatalf("rm = %v, session kept: %t", err, a.Store.Exists(s.ID))
	}
}

// One corrupt checkpoint must not hide the operations that still need recovery.
func TestJournalListsPastCorruptRecord(t *testing.T) {
	var out bytes.Buffer
	a := &App{Store: session.Store{Dir: t.TempDir()}, Out: &out, Err: io.Discard}
	s := &session.Session{ID: "1207-150001", Backend: "ssh", Profile: "bench"}
	interruptedLaunch(t, a, s)
	if err := os.WriteFile(filepath.Join(a.journalDir(), "1207-150000.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 { // text, then JSON
		out.Reset()
		if err := a.dispatch(t.Context(), []string{"journal"}); err == nil || !strings.Contains(err.Error(), "invalid operation journal for 1207-150000") {
			t.Errorf("journal = %v, want the corrupt record named", err)
		}
		if !strings.Contains(out.String(), s.ID) {
			t.Errorf("journal = %q, want %s listed", out.String(), s.ID)
		}
		a.json = true
	}
}
