package retry

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"
)

var fast = Policy{Attempts: 3, Base: time.Millisecond, Max: time.Millisecond}

// record returns a Policy sleep that appends every wait to dst.
func record(dst *[]time.Duration) func(context.Context, time.Duration) error {
	return func(_ context.Context, d time.Duration) error { *dst = append(*dst, d); return nil }
}

func TestDo(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	calls := 0
	if err := Do(context.Background(), fast, func() error { calls++; return boom }); !errors.Is(err, boom) || calls != 3 {
		t.Errorf("transient: err %v after %d calls, want boom after 3", err, calls)
	}
	calls = 0
	if err := Do(context.Background(), fast, func() error { calls++; return Permanent(boom) }); err != boom || calls != 1 {
		t.Errorf("permanent: err %v after %d calls, want unwrapped boom after 1", err, calls)
	}
	calls = 0
	if err := Do(context.Background(), fast, func() error { calls++; return fmt.Errorf("wrap: %w", Permanent(boom)) }); err != boom || calls != 1 {
		t.Errorf("wrapped permanent: err %v after %d calls, want unwrapped boom after 1 (no wrap text)", err, calls)
	}
	calls = 0
	err := Do(context.Background(), fast, func() error {
		if calls++; calls < 2 {
			return boom
		}
		return nil
	})
	if err != nil || calls != 2 {
		t.Errorf("recovering: err %v after %d calls", err, calls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls = 0
	slow := Policy{Attempts: 3, Base: time.Hour, Max: time.Hour}
	if err := Do(ctx, slow, func() error { calls++; return boom }); !errors.Is(err, context.Canceled) || !errors.Is(err, boom) || calls != 1 {
		t.Errorf("cancelled: err %v after %d calls, want joined boom+context.Canceled after 1", err, calls)
	}
	calls = 0
	if err := Do(context.Background(), Policy{Attempts: 0, Base: time.Millisecond, Max: time.Millisecond}, func() error { calls++; return boom }); !errors.Is(err, boom) || calls != 1 {
		t.Errorf("zero attempts: err %v after %d calls, want boom after 1 (at least one try)", err, calls)
	}
	calls = 0
	start := time.Now()
	if err := Do(context.Background(), Policy{Attempts: 0, Base: time.Hour, Max: time.Hour}, func() error { calls++; return boom }); !errors.Is(err, boom) || calls != 1 || time.Since(start) > time.Second {
		t.Errorf("zero attempts: err %v after %d calls in %s, want one immediate call", err, calls, time.Since(start))
	}
}

// TestDoVirtualSleep verifies Policy.Sleep replaces real backoff timers: a 1h base
// with a recording fake completes instantly. This is the seam github/vm/grok thread
// cli.App.Sleep through, so a seeded run replays by attempt count.
func TestDoVirtualSleep(t *testing.T) {
	var waits []time.Duration
	boom := errors.New("boom")
	calls := 0
	err := Do(context.Background(), Policy{Attempts: 4, Base: time.Hour, Max: 90 * time.Minute, Sleep: record(&waits)}, func() error { calls++; return boom })
	if !errors.Is(err, boom) || calls != 4 {
		t.Fatalf("err %v after %d calls, want boom after 4", err, calls)
	}
	want := []time.Duration{time.Hour, 90 * time.Minute, 90 * time.Minute}
	if !reflect.DeepEqual(waits, want) {
		t.Errorf("waits = %v, want virtual %v", waits, want)
	}
	// Zero Max is uncapped, not a cap at zero: waits keep doubling from Base.
	waits = nil
	_ = Do(context.Background(), Policy{Attempts: 4, Base: time.Hour, Max: 0, Sleep: record(&waits)}, func() error { return boom })
	want = []time.Duration{time.Hour, 2 * time.Hour, 4 * time.Hour}
	if !reflect.DeepEqual(waits, want) {
		t.Errorf("zero-Max waits = %v, want uncapped %v", waits, want)
	}
	// Zero wait still goes through Policy.Sleep (d<=0 is Sleep's shortcut,
	// not the injected seam's): a simulator counting steps sees it.
	waits = nil
	_ = Do(context.Background(), Policy{Attempts: 2, Sleep: record(&waits)}, func() error { return boom })
	if len(waits) != 1 || waits[0] != 0 {
		t.Errorf("zero-base waits = %v, want [0s] through the seam", waits)
	}
	// A sleep error joins the operation error, as a cancelled timer does.
	calls = 0
	sleepErr := func(context.Context, time.Duration) error { return context.Canceled }
	if err := Do(context.Background(), Policy{Attempts: 3, Base: time.Hour, Max: time.Hour, Sleep: sleepErr}, func() error { calls++; return boom }); !errors.Is(err, boom) || !errors.Is(err, context.Canceled) || calls != 1 {
		t.Errorf("cancelled sleep: err %v after %d calls, want joined boom+canceled after 1", err, calls)
	}
	// Negative Base clamps to zero and never overflows positive after repeated doublings.
	waits = nil
	_ = Do(context.Background(), Policy{Attempts: 70, Base: -3 * time.Nanosecond, Sleep: record(&waits)}, func() error { return boom })
	for i, w := range waits {
		if w != 0 {
			t.Fatalf("negative-base wait[%d] = %v, want 0", i, w)
		}
	}
}
