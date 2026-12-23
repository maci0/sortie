package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/session"
)

// CLI side of agent resume (status/wait/attach): only grok implements
// Resume, so canResume is true exactly there, and resumeAgent fails soft
// (false, warning only) for every other backend, an unknown backend, and a
// grok session with no agent, never blocking or misreporting the caller's
// work. The resumed=true RPC is backend's TestGrokResumeOnlyFinished; here
// the endpoint/token are unreachable, so a grok agent with an empty HOME
// (no grok login) pins the failure path: StatusErr surfaces the token
// error, Resume reports it, and resumeAgent warns with the cause, since a
// silent dead-login resume loop lets a VM recycle mid-run.
func TestCanResumeAndResumeAgentWiring(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home) // no ~/.grok/auth.json: grok RPC fails at the token

	grokS := &session.Session{ID: "1207-150000", Backend: "grok", Agent: "bc-1"}
	for _, tc := range []struct {
		name string
		s    *session.Session
		want bool
	}{
		{"grok", grokS, true},
		{"ssh", &session.Session{ID: "1207-150000", Backend: "ssh", Transport: session.TransportSSH, Addr: "box:22"}, false},
		{"agy", &session.Session{ID: "1207-150000", Backend: "agy"}, false},
		{"unknown", &session.Session{ID: "1207-150000", Backend: "nosuch"}, false},
	} {
		if got := canResume(tc.s); got != tc.want {
			t.Errorf("canResume(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}

	// Non-resumable backends and a grok session with no agent: silent false.
	for _, tc := range []struct {
		name string
		s    *session.Session
	}{
		{"ssh", &session.Session{ID: "1207-150000", Backend: "ssh", Transport: session.TransportSSH, Addr: "box:22"}},
		{"agy", &session.Session{ID: "1207-150000", Backend: "agy"}},
		{"unknown", &session.Session{ID: "1207-150000", Backend: "nosuch"}},
		{"grok no agent", &session.Session{ID: "1207-150000", Backend: "grok"}},
	} {
		errb := &bytes.Buffer{}
		app := &App{Out: &bytes.Buffer{}, Err: errb}
		if app.resumeAgent(context.Background(), tc.s, false) {
			t.Errorf("resumeAgent(%s) = true, want false", tc.name)
		}
		if errb.Len() != 0 {
			t.Errorf("resumeAgent(%s) wrote %q, want silence", tc.name, errb.String())
		}
	}

	// Grok with an agent but no login: nothing is followed up or claimed,
	// but the token failure warns with its cause.
	for _, raw := range []bool{false, true} {
		errb := &bytes.Buffer{}
		app := &App{Out: &bytes.Buffer{}, Err: errb}
		if app.resumeAgent(context.Background(), grokS, raw) {
			t.Errorf("resumeAgent(grok, no login, raw=%v) = true, want false", raw)
		}
		if !strings.Contains(errb.String(), "grok login") {
			t.Errorf("resumeAgent(grok, no login, raw=%v) wrote %q, want warning naming the login cause", raw, errb.String())
		}
	}

	// A cancelled caller ctx suppresses output entirely.
	errb := &bytes.Buffer{}
	app := &App{Out: &bytes.Buffer{}, Err: errb}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if app.resumeAgent(ctx, grokS, false) {
		t.Error("resumeAgent(cancelled) = true, want false")
	}
	if errb.Len() != 0 {
		t.Errorf("resumeAgent(cancelled) wrote %q, want silence", errb.String())
	}
}

type failingResumer struct{ err error }

func (r failingResumer) Resume(context.Context, *session.Session) (bool, error) { return false, r.err }

// wait and attach poll, so a declined agent is reported once each. Other failures repeat.
func TestResumeWarnsDeclinedOnce(t *testing.T) {
	errb := &bytes.Buffer{}
	app := &App{Err: errb}
	declined := failingResumer{fmt.Errorf("agent %w", backend.ErrDeclined)}
	for range 3 {
		for _, agent := range []string{"bc-1", "bc-2"} {
			app.resumeWith(t.Context(), declined, &session.Session{Agent: agent}, false)
		}
		app.resumeWith(t.Context(), failingResumer{errors.New("unreadable")}, &session.Session{Agent: "bc-1"}, false)
	}
	if n := strings.Count(errb.String(), "declined"); n != 2 {
		t.Errorf("%d decline warnings for two agents:\n%s", n, errb)
	}
	if n := strings.Count(errb.String(), "unreadable"); n != 3 {
		t.Errorf("%d other warnings, want 3", n)
	}
}
