package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func TestKeepaliveContinuesAfterSessionRemoval(t *testing.T) {
	store := session.Store{Dir: t.TempDir()}
	ids := []string{"20261214-120000", "20261214-120001"}
	for _, id := range ids {
		if err := store.Save(&session.Session{ID: id, Backend: "grok", Dir: t.TempDir()}); err != nil {
			t.Fatal(err)
		}
	}
	var warnings bytes.Buffer
	polls := 0
	app := &App{Store: store, Err: &warnings, Sleep: func(context.Context, time.Duration) error {
		if polls == len(ids) {
			t.Fatal("keepalive slept after all sessions were removed")
		}
		err := store.Remove(ids[polls])
		polls++
		return err
	}}
	if err := app.keepalive(t.Context(), ids); err != nil || polls != 2 || strings.Count(warnings.String(), "session removed") != 2 {
		t.Fatalf("keepalive: polls=%d warnings=%q err=%v", polls, &warnings, err)
	}
}

func TestKeepaliveDeduplicatesNamesAndStopsOnReplacement(t *testing.T) {
	store := session.Store{Dir: t.TempDir()}
	s := &session.Session{ID: "20261214-120000", Name: "worker", Backend: "grok", Profile: "shell", Created: time.Now().UTC()}
	if err := store.Save(s); err != nil {
		t.Fatal(err)
	}
	var warnings bytes.Buffer
	app := &App{Store: store, Err: &warnings, Sleep: func(context.Context, time.Duration) error {
		if s.Name == "" {
			t.Fatal("continued polling a replacement")
		}
		s.Name = ""
		s.Created = s.Created.Add(time.Second)
		return store.Save(s)
	}}
	if err := app.keepalive(t.Context(), []string{"worker", s.ID}); err != nil || strings.Count(warnings.String(), "session removed") != 1 {
		t.Fatalf("warnings=%q err=%v", &warnings, err)
	}
	if err := app.keepalive(t.Context(), []string{""}); err == nil {
		t.Fatal("empty argument selected an implicit session")
	}
}

func TestKeepaliveSlowProbeDoesNotBlockPeers(t *testing.T) {
	a := &App{Store: session.Store{Dir: t.TempDir()}}
	var targets []*session.Session
	for _, id := range []string{"20261214-120000", "20261214-120001"} {
		s := &session.Session{ID: id, Backend: "grok", Agent: "original"}
		if err := a.Store.Save(s); err != nil {
			t.Fatal(err)
		}
		targets = append(targets, s)
	}
	second := make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	errs := a.pollKeepalive(ctx, targets, func(ctx context.Context, s *session.Session, op string) error {
		if op != "resume" {
			t.Errorf("unexpected operation %q", op)
		}
		if s.ID == targets[0].ID {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-second:
			}
		} else {
			close(second)
		}
		return nil
	})
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("poll errors %v", errs)
	}
}
