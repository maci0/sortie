package cli

import (
	"context"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/ntfy"
)

// App.Sleep (the `wait` poll seam) must reach the ntfy client provisionCloud
// polls with, else a simulated launch burns real 5s poll intervals while
// App.Sleep advances virtual time. start() wires it via
// ntfy.Default().WithSleep(a.Sleep); this pins that the chained client carries
// the injected func (internal/ntfy/virtual_sleep_test.go pins that the client
// sleeps through it).
func TestAppSleepReachesNtfy(t *testing.T) {
	t.Parallel()
	called := false
	app := &App{Sleep: func(_ context.Context, _ time.Duration) error { called = true; return nil }}
	c := ntfy.Default().WithSleep(app.Sleep)
	if c.Sleep == nil {
		t.Fatal("WithSleep left Sleep nil")
	}
	// Call the chained func directly: through WaitAddress the injected
	// nil-returning sleep would loop forever, and an alive check failing
	// on the first poll never reaches sleep.
	if err := c.Sleep(context.Background(), time.Hour); err != nil || !called {
		t.Errorf("chained Sleep dispatch: err=%v called=%v, want nil/true", err, called)
	}
	// Nil App.Sleep keeps the real-timer client (production wiring).
	if got := ntfy.Default().WithSleep((&App{}).Sleep); got.Sleep != nil {
		t.Error("nil App.Sleep must leave Client.Sleep nil (real timer)")
	}
}
