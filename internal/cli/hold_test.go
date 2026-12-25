package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/sshtest"
)

// holdingBackend gives reachable machines whose agents decide later: agent n does decisions[n], the last one
// for good.
type holdingBackend struct {
	failingBackend
	srv       *sshtest.Server
	decisions []string
	asked     int // checks of the agent at hand
	checks    int
	started   []string
	released  []string
}

func (b *holdingBackend) Provision(_ context.Context, s *session.Session, env backend.Env) error {
	if s.Agent != "" || s.Addr != "" || s.Transport != "" {
		return fmt.Errorf("agent started beside %q at %q", s.Agent, s.Addr)
	}
	s.Agent = fmt.Sprintf("bc-%d", len(b.started)+1)
	b.started, b.asked = append(b.started, s.Agent), 0
	s.Transport, s.Addr, s.User = session.TransportSSH, b.srv.Addr, "tester"
	return env.Persist(s)
}

func (b *holdingBackend) HoldDeclined(_ context.Context, s *session.Session) error {
	b.asked++
	b.checks++
	if b.asked < 3 {
		return nil
	}
	switch b.decisions[min(len(b.started), len(b.decisions))-1] {
	case "hold":
		return os.WriteFile(filepath.Join(b.srv.Home, strings.TrimPrefix(backend.HoldingFile, "~/")), nil, 0o600)
	case "decline":
		return fmt.Errorf("agent %s %w", s.Agent, backend.ErrSetupDeclined)
	case "fail":
		return errAgentFailed
	}
	return nil
}

func (b *holdingBackend) Release(_ context.Context, s *session.Session) error {
	if s.Agent != "" {
		b.released = append(b.released, s.Agent)
	}
	return nil
}

var errAgentFailed = errors.New("agent failed")

// With SSH up before the agent decides, a refusal still gets a new agent, and nothing of the user's has run
// on the machine of the one that refused.
func TestLaunchWaitsForAgentToHold(t *testing.T) {
	const work = "echo ran >> work"
	for _, tc := range []struct {
		name      string
		decisions []string
		profile   string
		setup     bool
		message   string
		started   int
		waits     bool
		runs      int
		warns     string
		want      error
	}{
		{"holds", []string{"hold"}, remote.ProfileShell, true, "", 1, true, 1, "", nil},
		{"second agent holds", []string{"decline", "hold"}, remote.ProfileShell, true, "", 2, true, 1, "asking a new agent (2 of 3)", nil},
		{"every agent declines", []string{"decline"}, remote.ProfileShell, true, "", launchAgents, true, 0, "asking a new agent (3 of 3)", backend.ErrSetupDeclined},
		{"workload", []string{"decline"}, "docker", false, "", launchAgents, true, 0, "", backend.ErrSetupDeclined},
		{"agent fails", []string{"fail"}, remote.ProfileShell, true, "", 1, true, 0, "", errAgentFailed},
		{"undecided", []string{"think"}, remote.ProfileShell, true, "", 1, true, 1, "warning: agent bc-1 has not started to hold the machine after 3m0s", nil},
		{"plain shell does not wait", []string{"decline"}, remote.ProfileShell, false, "", 1, false, 0, "", nil},
		{"message comes first", []string{"decline"}, remote.ProfileShell, true, "open an issue", 1, false, 1, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server := t.TempDir(), t.TempDir()
			t.Setenv("HOME", client)
			t.Setenv("SORTIE_SSH_KEY", "")
			t.Setenv("SSH_AUTH_SOCK", "")
			b := &holdingBackend{srv: sshtest.Start(t, client, server), decisions: tc.decisions}
			clock, errb := time.Now(), &bytes.Buffer{}
			a := &App{Store: session.Store{Dir: t.TempDir()}, Out: io.Discard, Err: errb,
				Now:   func() time.Time { return clock },
				Sleep: func(ctx context.Context, d time.Duration) error { clock = clock.Add(d); return ctx.Err() },
			}
			flags := runFlags{backend: "ssh", profile: tc.profile, message: tc.message}
			if tc.setup {
				flags.setup = [][]byte{[]byte(work)}
			}
			s, err := a.start(t.Context(), &launch{backend: b, flags: flags})
			if !errors.Is(err, tc.want) || len(b.started) != tc.started {
				t.Fatalf("started %q, err = %v\n%s", b.started, err, errb)
			}
			if waited := b.checks > 0; waited != tc.waits {
				t.Errorf("asked the agent %d times", b.checks)
			}
			ran, _ := os.ReadFile(filepath.Join(server, "work"))
			if n := strings.Count(string(ran), "ran"); n != tc.runs {
				t.Errorf("setup script ran %d times, want %d", n, tc.runs)
			}
			if err != nil && slices.ContainsFunc(b.srv.Commands(), func(c string) bool { return strings.Contains(c, "launch.sh") }) {
				t.Error("started the workload for an agent that does not hold the machine")
			}
			if !strings.Contains(errb.String(), tc.warns) {
				t.Errorf("output lacks %q:\n%s", tc.warns, errb)
			}
			kept := b.started
			if err == nil {
				kept = b.started[:len(b.started)-1]
				if saved, lerr := a.Store.Load(s.ID); lerr != nil || saved.Agent != b.started[len(b.started)-1] {
					t.Errorf("saved %+v, %v", saved, lerr)
				}
			}
			if !slices.Equal(b.released, kept) {
				t.Errorf("released %q, want %q", b.released, kept)
			}
		})
	}
}
