package backend

import (
	"context"
	"os"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// Once the tmux session exists, agy.Status decides Refused/Failed/Running
// from the session log. Pins the full Status mapping (the log-tail reader
// is pinned separately): a swapped or removed marker check
// (RESOURCE_EXHAUSTED as Running, "Failed to send message" as Refused)
// passes the tmux-only tests while ls/status lies.
func TestAgyStatusLogClassification(t *testing.T) {
	s := &session.Session{ID: "1207-150000"}
	a := agy{}
	stubTmux(t, 0)
	agyCacheDir(t)
	writeLog := func(body string) {
		t.Helper()
		if err := os.WriteFile(agyLogPath(s), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeLog("RESOURCE_EXHAUSTED: limit of 15 running environments\n")
	if got := a.Status(context.Background(), s); got != Refused {
		t.Errorf("Status(RESOURCE_EXHAUSTED log) = %q, want %q", got, Refused)
	}
	writeLog("Failed to send message: boom\n")
	if got := a.Status(context.Background(), s); got != Failed {
		t.Errorf("Status(Failed to send message log) = %q, want %q", got, Failed)
	}
	// Refusal wins when both markers appear (checked first).
	writeLog("Failed to send message\nRESOURCE_EXHAUSTED\n")
	if got := a.Status(context.Background(), s); got != Refused {
		t.Errorf("Status(both markers) = %q, want %q (refusal checked first)", got, Refused)
	}
	writeLog("all quiet\n")
	if got := a.Status(context.Background(), s); got != Running {
		t.Errorf("Status(clean log) = %q, want %q", got, Running)
	}
	// Missing log with a live tmux session is Unknown, never Running: Status
	// cannot tell a dead agent from an unread log.
	if err := os.Remove(agyLogPath(s)); err != nil {
		t.Fatal(err)
	}
	if got := a.Status(context.Background(), s); got != Unknown {
		t.Errorf("Status(missing log, live tmux) = %q, want %q", got, Unknown)
	}
}

// With no tmux session, Release must still remove the agy log (its only
// local side effect besides kill-session) and return nil; a stale log would
// resurrect Refused/Failed on a later Status once a new session reuses the
// ID.
func TestAgyReleaseAbsentSessionRemovesLog(t *testing.T) {
	s := &session.Session{ID: "1207-150000"}
	a := agy{}
	stubTmux(t, 1) // has-session exits 1: absent
	agyCacheDir(t)
	if err := os.WriteFile(agyLogPath(s), []byte("RESOURCE_EXHAUSTED\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.Release(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(agyLogPath(s)); !os.IsNotExist(err) {
		t.Errorf("Release left the agy log behind (stat err = %v); a reused ID would inherit its refusal marker", err)
	}
	// kill-session path: the stub exits 0 for every call, so has-session and
	// kill-session both pass.
	stubTmux(t, 0)
	if err := os.WriteFile(agyLogPath(s), []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.Release(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(agyLogPath(s)); !os.IsNotExist(err) {
		t.Errorf("Release (kill path) left the agy log behind (stat err = %v)", err)
	}
}
