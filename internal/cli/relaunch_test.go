package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
)

// decliningBackend refuses its first agents, then ends the launch with after.
type decliningBackend struct {
	failingBackend
	refusals   int
	after      error
	releaseErr error
	started    []string
	released   []string
	rendezvous []backend.Rendezvous
	check      func(*session.Session)
}

func (b *decliningBackend) Provision(_ context.Context, s *session.Session, env backend.Env) error {
	b.check(s)
	b.rendezvous = append(b.rendezvous, env.Rendezvous)
	s.Agent = fmt.Sprintf("bc-%d", len(b.started)+1)
	s.Topic = fmt.Sprintf("sortie-%032x", len(b.started)+1)
	b.started = append(b.started, s.Agent)
	if err := env.Persist(s); err != nil {
		return err
	}
	if len(b.started) <= b.refusals {
		return fmt.Errorf("agent %s %w (agent's last message: %q)", s.Agent, backend.ErrSetupDeclined, "I won't")
	}
	return b.after
}

func (b *decliningBackend) Release(_ context.Context, s *session.Session) error {
	if b.releaseErr != nil {
		return b.releaseErr
	}
	if s.Agent != "" {
		b.released = append(b.released, s.Agent)
	}
	return nil
}

func TestLaunchAsksNewAgentAfterRefusal(t *testing.T) {
	broken := errors.New("status unreadable")
	stop := errors.New("no address")
	for _, tc := range []struct {
		name       string
		refusals   int
		message    string
		releaseErr error
		started    int
		want       error
	}{
		{"accepted at once", 0, "", nil, 1, stop},
		{"second agent accepts", 1, "", nil, 2, stop},
		{"every agent refuses", 9, "", nil, launchAgents, backend.ErrSetupDeclined},
		{"message is not repeated", 9, "open an issue", nil, 1, backend.ErrSetupDeclined},
		{"unreleased agent blocks another", 9, "", broken, 1, broken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			errb := &bytes.Buffer{}
			a := &App{Store: session.Store{Dir: t.TempDir()}, Out: io.Discard, Err: errb}
			b := &decliningBackend{refusals: tc.refusals, after: stop, releaseErr: tc.releaseErr}
			b.check = func(s *session.Session) {
				saved, err := a.Store.Load(s.ID)
				if err != nil || saved.Agent != "" || saved.Topic != "" || s.Agent != "" || s.Topic != "" {
					t.Errorf("agent started beside %q with topic %q, %v", s.Agent, s.Topic, err)
				}
				if len(b.released) != len(b.started) {
					t.Errorf("released %q of %q before the next agent", b.released, b.started)
				}
			}
			l := &launch{backend: b, flags: runFlags{backend: "grok", profile: remote.ProfileShell, message: tc.message, rendezvous: backend.RendezvousTailcat}}
			s, err := a.start(t.Context(), l)
			if !errors.Is(err, tc.want) || len(b.started) != tc.started {
				t.Fatalf("started %q, err = %v", b.started, err)
			}
			if got := strings.Count(errb.String(), "asking a new agent"); got != tc.started-1 {
				t.Errorf("announced %d relaunches:\n%s", got, errb)
			}
			if kept := a.Store.Exists(s.ID); kept != (tc.releaseErr != nil) {
				t.Errorf("session kept = %v", kept)
			}
			if tc.releaseErr == nil && !slices.Equal(b.released, b.started) {
				t.Errorf("released %q of %q", b.released, b.started)
			}
			for i, r := range b.rendezvous[1:] {
				if r == b.rendezvous[i] {
					t.Error("reused the rendezvous of a declined agent")
				}
			}
		})
	}
}
