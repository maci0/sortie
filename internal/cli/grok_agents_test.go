package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/session"
)

const testAgent = "bc-420b0603-12e7-47ba-9217-5500e0ac8a0b"

// rm AGENT archives only an agent no session tracks, and only with --force: a tracked agent goes
// through rm SESSION (which checks its checkout); an untracked one cannot be checked.
func TestRemoveGrokAgent(t *testing.T) {
	f := newFixture(t)
	f.s.Backend, f.s.Agent, f.s.Workdir, f.s.Transport = "grok", testAgent, "/workspace", "tailcat"
	f.s.Addr = "tc12345678901234567890"
	if err := f.app.Store.Save(f.s); err != nil {
		t.Fatal(err)
	}
	if err := f.run("rm", "--force", testAgent); err == nil || !strings.Contains(err.Error(), "sortie rm "+f.s.ID) {
		t.Errorf("rm of a tracked agent = %v; want a pointer to rm %s", err, f.s.ID)
	}
	if !f.app.Store.Exists(f.s.ID) {
		t.Error("rm of a tracked agent forgot its session")
	}

	other := "bc-11111111-2222-3333-4444-555555555555"
	if err := f.run("rm", other); err == nil || !strings.Contains(err.Error(), "rm --force "+other) {
		t.Errorf("rm of an untracked agent = %v; want a refusal naming rm --force", err)
	}
	// --force reaches the archive: with no grok login (newFixture's HOME) Release fails at the token.
	if err := f.run("rm", "--force", other); err == nil || !strings.Contains(err.Error(), "grok login") {
		t.Errorf("rm --force of an untracked agent = %v; want the archive attempted", err)
	}
}

func TestDoctorListsUntrackedGrokAgents(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".grok"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".grok", "auth.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	old := grokSortieAgents
	t.Cleanup(func() { grokSortieAgents = old })
	doctor := func(store session.Store) string {
		out := &bytes.Buffer{}
		app := &App{Out: out, Err: &bytes.Buffer{}, Store: store}
		_ = app.doctor(context.Background(), []string{"--backend=grok", "--profile=shell"})
		return out.String()
	}

	agents := []backend.GrokAgent{
		{ID: "bc-run-a", Name: "shell VM o/r@main (20261209-153948)", Status: backend.Running},
		{ID: testAgent, Name: "gauntlet o/r@main (20261209-153948)", Status: backend.Finished},
		{ID: "bc-paused", Name: "p", Status: backend.Stopped, Paused: true},
		{ID: "bc-new-state", Name: "n", Status: backend.Unknown},
	}
	grokSortieAgents = func(context.Context) ([]backend.GrokAgent, error) { return agents, nil }
	store := session.Store{Dir: t.TempDir()}
	if err := store.Save(&session.Session{ID: "20261209-153948", Backend: "grok", Agent: "bc-run-a", Dir: "/tmp", Repo: "o/r"}); err != nil {
		t.Fatal(err)
	}
	out := doctor(store)
	for _, want := range []string{
		`warn  Grok agent ` + testAgent + ` (finished) "gauntlet o/r@main (20261209-153948)": no session tracks it; sortie rm --force ` + testAgent + ` releases it and deletes its conversation`,
		`warn  Grok agent bc-paused (paused) "p"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor output lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, `warn  Grok agent bc-new-state (unknown) "n": no session tracks it`) ||
		strings.Contains(out, "rm --force bc-new-state") { // Release refuses an agent in an unknown state
		t.Errorf("doctor on an agent in an unknown state:\n%s", out)
	}
	if strings.Contains(out, "bc-run-a ") {
		t.Errorf("doctor lists the agent a session tracks:\n%s", out)
	}

	grokSortieAgents = func(context.Context) ([]backend.GrokAgent, error) { return nil, errors.New("provider down") }
	if out := doctor(store); !strings.Contains(out, "warn  Grok agents sortie launched: provider down") {
		t.Errorf("doctor hides an unreadable agent list:\n%s", out)
	}
	grokSortieAgents = func(context.Context) ([]backend.GrokAgent, error) { return agents[:1], nil }
	if out := doctor(store); !strings.Contains(out, "ok    Grok agents sortie launched: every live one has a session") {
		t.Errorf("doctor with every agent tracked:\n%s", out)
	}
}
