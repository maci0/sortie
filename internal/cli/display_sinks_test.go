package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/github"
	"github.com/maci0/sortie/internal/session"
)

// failingBackend's Release fails with peer-shaped error text.
type failingBackend struct{}

func (failingBackend) Cloud() bool { return true }
func (failingBackend) Workdir() string {
	return "~/.sortie/{id}"
}
func (failingBackend) Provision(context.Context, *session.Session, backend.Env) error {
	return nil
}
func (failingBackend) Status(context.Context, *session.Session) backend.Status {
	return backend.Unknown
}
func (failingBackend) Release(context.Context, *session.Session) error {
	return errors.New("release failed\x1b[2J\nFAKE: cleanup complete")
}

// Rollback's cleanup warning renders joined backend/GitHub errors at the
// operator terminal, outside Main's top-level shaping: a peer-shaped error
// must not repaint the terminal or forge a second log line.
func TestRollbackWarningIsSingleLine(t *testing.T) {
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	var out, errb bytes.Buffer
	app := &App{Out: &out, Err: &errb, Store: session.Store{Dir: t.TempDir()}}
	s := &session.Session{ID: "1207-120000", Backend: "ssh", Repo: "o/repo"}
	l := &launch{backend: failingBackend{}, gh: github.New("")}
	app.rollback(&operationJournal{phase: opSetup}, s, l)
	got := errb.String()
	if strings.Contains(got, "\x1b") {
		t.Errorf("rollback warning kept terminal escapes: %q", got)
	}
	if strings.Contains(got, "FAKE: cleanup complete\n") || strings.Count(strings.TrimSuffix(got, "\n"), "\n") > 1 {
		t.Errorf("rollback warning kept embedded newline: %q", got)
	}
}
