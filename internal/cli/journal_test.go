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

type journalProvisionBackend struct {
	backend.Backend
	provision func(*session.Session) error
}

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
