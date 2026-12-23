package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// ls names why a machine reads unknown (here: no grok login, so the RPC
// token load fails); a bare "unknown" sends the operator debugging the
// provider instead of their login.
func TestListWarnsProbeCause(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home) // no ~/.grok/auth.json
	dir := t.TempDir()
	st := session.Store{Dir: dir}
	s := &session.Session{ID: "1207-150000", Backend: "grok", Repo: "o/repo", Branch: "main", Agent: "bc-1", Transport: session.TransportTailcat, Addr: "tcAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}
	if err := st.Save(s); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	app := &App{Out: &out, Err: &errb, Store: st}
	if err := app.list(context.Background(), "ls"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "unknown") {
		t.Errorf("ls output = %q, want unknown machine column", out.String())
	}
	if !strings.Contains(errb.String(), s.ID) || !strings.Contains(errb.String(), "grok login") {
		t.Errorf("ls stderr = %q, want warning naming session and login cause", errb.String())
	}
}

// soleLaunch on a corrupt store warns with the List cause rather than
// silently disabling the Grok install (fail-closed, but visible).
func TestSoleLaunchWarnsListError(t *testing.T) {
	dir := t.TempDir()
	st := session.Store{Dir: dir}
	// A corrupt session file makes List error.
	if err := os.WriteFile(filepath.Join(dir, "1207-999999.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	var errb bytes.Buffer
	app := &App{Store: st, Err: &errb}
	me := &session.Session{ID: "1207-150000", Backend: "grok", Repo: "o/repo"}
	if app.soleLaunch(me) {
		t.Fatal("soleLaunch on corrupt store = true, want false (fail closed)")
	}
	if !strings.Contains(errb.String(), "Grok install") {
		t.Errorf("soleLaunch stderr = %q, want warning naming the gate", errb.String())
	}
}
