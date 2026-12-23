package cli

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/vm"
)

// fakeSleep sets a.Sleep and, when t ends, clears the copies dispatch left in vm and backend: a later
// test that dials without dispatch would retry on them.
func fakeSleep(t *testing.T, a *App, sleep func(context.Context, time.Duration) error) {
	t.Helper()
	a.Sleep = sleep
	t.Cleanup(func() {
		vm.SetDialSleep(nil)
		backend.SetRPCSleep(nil)
	})
}

// App.Sleep reaches the package-level seams (vm.DialSleep, backend rpcSleep via
// SetRPCSleep) that dial/RPC call sites with no App value would otherwise burn
// real backoff on; nil App.Sleep restores the real timers. Every command passes
// through dispatch, so `version` and a usage error test it with no machine.
// Reading vm.DialSleep directly is safe: no other goroutine runs.
func TestDispatchMirrorsSleepIntoRetrySeams(t *testing.T) {
	oldDial := vm.DialSleep
	defer func() { vm.SetDialSleep(oldDial) }()
	called := false
	app := &App{Version: "v1", Out: &bytes.Buffer{}, Err: &bytes.Buffer{},
		Sleep: func(_ context.Context, _ time.Duration) error { called = true; return nil }}
	if err := app.dispatch(context.Background(), []string{"version"}); err != nil {
		t.Fatal(err)
	}
	if vm.DialSleep == nil {
		t.Error("dispatch left DialSleep nil with App.Sleep set")
	}
	if err := vm.DialSleep(context.Background(), time.Second); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Error("vm.DialSleep did not dispatch to App.Sleep")
	}
	// backend.rpcSleep has no exported reader: its clearing is proven in
	// backend's TestRPCSleepSeam, the dial seam proves this dispatch path.
	// No manual SetRPCSleep(nil): that would prove the setter, not dispatch.
	app2 := &App{Version: "v1", Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}
	// Unknown --bogus: dispatch returns a usageError before the clearing is
	// observable through output, so assert the error, then the cleared seam.
	derr := app2.dispatch(context.Background(), []string{"--bogus"})
	if derr == nil {
		t.Error("dispatch(--bogus) succeeded, want usage error")
	}
	if vm.DialSleep != nil {
		t.Error("nil App.Sleep must restore real dial timer, got non-nil DialSleep")
	}
}
