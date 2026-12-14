package cli

import (
	"testing"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/session"
)

// Only one launch per repo may boot tailcat from the repo's environment: another launch for the
// same repo still waiting for its address blocks it, a crashed (old) or finished one does not.
func TestSoleLaunch(t *testing.T) {
	now := time.Date(2026, 12, 8, 1, 0, 0, 0, time.UTC)
	st := session.Store{Dir: t.TempDir()}
	app := &App{Store: st, Now: func() time.Time { return now }}
	me := &session.Session{ID: "20261208-010000", Backend: "grok", Repo: "o/r", Created: now}
	if err := st.Save(me); err != nil {
		t.Fatal(err)
	}
	if !app.soleLaunch(me) {
		t.Fatal("alone: soleLaunch = false")
	}
	for _, o := range []*session.Session{
		{ID: "20261208-003000", Backend: "grok", Repo: "o/r", Created: now.Add(-backend.BootWindow() - time.Minute)},
		{ID: "20261208-005500", Backend: "grok", Repo: "o/r", Created: now.Add(-5 * time.Minute),
			Transport: session.TransportTailcat, Addr: "tc" + "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"},
		{ID: "20261208-005600", Backend: "grok", Repo: "o/other", Created: now.Add(-time.Minute)},
	} {
		if err := st.Save(o); err != nil {
			t.Fatal(err)
		}
	}
	if !app.soleLaunch(me) {
		t.Error("old, addressed and other-repo sessions block the Grok install")
	}
	pending := &session.Session{ID: "20261208-005700", Backend: "grok", Repo: "o/r", Created: now.Add(-3 * time.Minute)}
	if err := st.Save(pending); err != nil {
		t.Fatal(err)
	}
	if app.soleLaunch(me) {
		t.Error("a pending launch for the same repo does not block the Grok install")
	}
	// A zero Created (legacy/minimal) counts as a crashed launch, not a
	// forever-pending one that blocks every later launch of the repo
	// (now.Sub(zero) saturates).
	zeroed := &session.Session{ID: "20261208-005800", Backend: "grok", Repo: "o/zero"}
	if err := st.Save(zeroed); err != nil {
		t.Fatal(err)
	}
	if !app.soleLaunch(&session.Session{ID: "20261208-005900", Backend: "grok", Repo: "o/zero", Created: now}) {
		t.Error("a zero-Created addressless session blocks the Grok install")
	}
	// A future Created (clock stepped back) clamps to pending, like
	// sessionAgeAt: a negative age must not read as long-expired.
	future := &session.Session{ID: "20261208-005950", Backend: "grok", Repo: "o/future", Created: now.Add(time.Hour)}
	if err := st.Save(future); err != nil {
		t.Fatal(err)
	}
	if app.soleLaunch(&session.Session{ID: "20261208-010100", Backend: "grok", Repo: "o/future", Created: now}) {
		t.Error("a future-Created addressless session does not block the Grok install")
	}
}
