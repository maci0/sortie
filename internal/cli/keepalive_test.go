package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func TestKeepaliveContinuesAfterSessionRemoval(t *testing.T) {
	store := session.Store{Dir: t.TempDir()}
	ids := []string{"20261214-120000", "20261214-120001"}
	for _, id := range ids {
		if err := store.Save(&session.Session{ID: id, Backend: "grok", Dir: t.TempDir()}); err != nil {
			t.Fatal(err)
		}
	}
	var warnings bytes.Buffer
	polls := 0
	app := &App{Store: store, Err: &warnings, Sleep: func(context.Context, time.Duration) error {
		if polls == len(ids) {
			t.Fatal("keepalive slept after all sessions were removed")
		}
		err := store.Remove(ids[polls])
		polls++
		return err
	}}
	if err := app.keepalive(t.Context(), ids); err != nil || polls != 2 || strings.Count(warnings.String(), "session removed") != 2 {
		t.Fatalf("keepalive: polls=%d warnings=%q err=%v", polls, &warnings, err)
	}
}
