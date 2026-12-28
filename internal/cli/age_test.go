package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

// A session created in the future (clock stepped back after the run started) must not show a
// huge negative age.
func TestSessionAgeClampsFuture(t *testing.T) {
	t.Parallel()
	if got := sessionAgeAt(time.Now(), time.Now().Add(time.Hour)); got != 0 {
		t.Errorf("sessionAgeAt(future) = %s, want 0", got)
	}
	if got := sessionAgeAt(time.Now(), time.Now().Add(-2*time.Hour)); got < 119*time.Minute || got > 2*time.Hour {
		t.Errorf("sessionAgeAt(-2h) = %s, want ~2h", got)
	}
	if got := sessionAgeAt(time.Now(), time.Time{}); got != 0 {
		t.Errorf("sessionAgeAt(zero) = %s, want 0 (unknown instant, not the saturated ~292y Sub(zero))", got)
	}
	if got := sessionAgeAt((&App{}).now(), time.Time{}); got != 0 {
		t.Errorf("sessionAgeAt(zero) = %s, want 0 (unknown instant, not a fabricated ~292y age)", got)
	}
	// An old instant still shows a large age, not clamped to zero.
	old := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	if got := sessionAgeAt(time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC), old); got < 25*365*24*time.Hour {
		t.Errorf("sessionAgeAt(old) = %s, want >25y", got)
	}
	// Zero Created renders as 0 age in ls, not the saturated ~292-year
	// duration (a legacy file would show as ancient).
	zeroApp := &App{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}
	zeroStore := session.Store{Dir: t.TempDir()}
	if err := zeroStore.Save(&session.Session{ID: "1207-150000", Backend: "ssh", Created: time.Time{}}); err != nil {
		t.Fatal(err)
	}
	zeroApp.Store = zeroStore
	if err := zeroApp.list(context.Background(), "ls"); err != nil {
		t.Fatal(err)
	}
	if out := zeroApp.Out.(*bytes.Buffer).String(); !strings.Contains(out, "1207-150000") || !strings.HasSuffix(out, "  -\n") {
		t.Errorf("list with zero Created = %q, want the row without an age", out)
	}
}
