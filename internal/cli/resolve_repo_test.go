package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// Where git cannot name the repo (it refuses another user's checkout, or Ctrl-C ended it), a command
// without an ID stays in the repo around the working directory. rm took the only session, another repo's.
func TestDefaultSessionStaysInRepoWithoutGit(t *testing.T) {
	work := t.TempDir()
	here, other := filepath.Join(work, "here"), filepath.Join(work, "other")
	sub := filepath.Join(here, "sub")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	git(t, here, "init", "-q")
	if err := os.Mkdir(filepath.Join(work, ".git"), 0700); err != nil { // not a repository
		t.Fatal(err)
	}
	old := resolveCtxTop
	t.Cleanup(func() { resolveCtxTop = old })
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	for name, ctx := range map[string]context.Context{"refused by git": t.Context(), "interrupted": stopped} {
		resolveCtxTop = func(ctx context.Context) (string, error) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			return "", os.ErrPermission
		}
		for _, tc := range []struct {
			cwd, dir string
			chosen   bool
		}{
			{sub, other, false},
			{sub, here, true},
			{work, other, true}, // outside a repo, the only session
		} {
			t.Chdir(tc.cwd)
			var out bytes.Buffer
			a := &App{Out: &out, Err: io.Discard, Store: session.Store{Dir: t.TempDir()}}
			s := &session.Session{ID: "1207-150000", Backend: "ssh", Transport: session.TransportSSH, Addr: "box:22", User: "u", Profile: "shell", Dir: tc.dir}
			if err := a.Store.Save(s); err != nil {
				t.Fatal(err)
			}
			err := a.remove(ctx, []string{"--dry-run"})
			if chosen := out.String() == s.ID+"\n"; chosen != tc.chosen || chosen != (err == nil) {
				t.Errorf("%s: in %s, rm chose a session of %s: %v, %v", name, tc.cwd, tc.dir, chosen, err)
			}
		}
	}
}
