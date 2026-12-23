package cli

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

// An explicit session id resolves without the repo-top git lookup, so a hung
// git or cancelled ctx cannot block a command that named its session. The
// stubbed lookup fails the test if called.
func TestResolveExplicitIDSkipsRepoLookup(t *testing.T) {
	st := session.Store{Dir: t.TempDir()}
	s := &session.Session{ID: "1207-150000", Backend: "ssh", Created: time.Now()}
	if err := st.Save(s); err != nil {
		t.Fatal(err)
	}
	app := &App{Store: st}
	old := resolveCtxTop
	resolveCtxTop = func(context.Context) (string, error) {
		return "", errors.New("repo lookup must not run for an explicit id")
	}
	t.Cleanup(func() { resolveCtxTop = old })

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // a dead ctx does not matter: no lookup happens
	got, err := app.resolve(ctx, "1207-150000")
	if err != nil {
		t.Fatalf("resolve(explicit) with cancelled ctx: %v", err)
	}
	if got.ID != "1207-150000" {
		t.Fatalf("resolve(explicit) = %s, want 1207-150000", got.ID)
	}
}

// Without an id, the repo-top lookup runs under the caller's ctx: cancellation
// cuts off a hanging stub, falling back, outside a repo, to the sole session.
func TestResolveIDLessHonorsCtx(t *testing.T) {
	t.Chdir(t.TempDir())
	st := session.Store{Dir: t.TempDir()}
	s := &session.Session{ID: "1207-150000", Backend: "ssh", Created: time.Now()}
	if err := st.Save(s); err != nil {
		t.Fatal(err)
	}
	app := &App{Store: st}
	old := resolveCtxTop
	resolveCtxTop = func(ctx context.Context) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}
	t.Cleanup(func() { resolveCtxTop = old })

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := app.resolve(ctx, "")
	if err != nil {
		t.Fatalf("resolve(id-less) with cancelled ctx: %v", err)
	}
	if got.ID != "1207-150000" {
		t.Fatalf("resolve(id-less) = %s, want the sole session via fallback", got.ID)
	}
}
