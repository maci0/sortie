package vm

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
)

// x/crypto/ssh copies stdout and stderr from separate goroutines; both
// writers share one budget. Under -race the shared counter must not race,
// and the cap must hold across streams, not per stream.
func TestOutputConcurrentStreamsSharedBudget(t *testing.T) {
	_, s := setup(t)
	v, err := Dial(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	// Flooding both streams past the 32MiB combined cap would be slow; many
	// concurrent runs maximise overlap of the two copy goroutines instead.
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			_, _ = v.OutputCtx(context.Background(),
				`python3 -c "import sys; sys.stdout.write('x'*300000); sys.stdout.flush(); sys.stderr.write('y'*300000); sys.stderr.flush()"`)
		})
	}
	wg.Wait()
}

func TestCappedWriterSharedBudgetCap(t *testing.T) {
	budget := &byteBudget{}
	budget.rem.Store(10)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var total int
	for range 16 {
		wg.Go(func() {
			n, _ := cappedWriter{w: io.Discard, budget: budget}.Write([]byte("12345"))
			mu.Lock()
			total += n
			mu.Unlock()
		})
	}
	wg.Wait()
	if total > 10 {
		t.Errorf("shared budget overrun: %d bytes accepted, cap 10", total)
	}
	if total != 10 {
		t.Errorf("accepted = %d, want cap 10 fully used", total)
	}
	if budget.rem.Load() != 0 {
		t.Errorf("budget rem = %d, want 0 (cap exhausted)", budget.rem.Load())
	}
}

// TestCappedWriterOverflowFlagAndRefund pins two behaviours the shared
// budget test above cannot see: (1) a refused write sets overflow, which
// OutputCtx reports as "output exceeds N byte limit", not a bare short
// write; (2) bytes a failing sink did not accept are refunded.
func TestCappedWriterOverflowFlagAndRefund(t *testing.T) {
	budget := &byteBudget{}
	budget.rem.Store(4)
	var overflow atomic.Bool
	w := cappedWriter{w: io.Discard, budget: budget, overflow: &overflow}
	if n, err := w.Write([]byte("1234")); n != 4 || err != nil || overflow.Load() {
		t.Fatalf("fitting write = %d, %v overflow=%v, want 4 nil false", n, err, overflow.Load())
	}
	if n, err := w.Write([]byte("x")); n != 0 || !overflow.Load() {
		t.Errorf("over-cap write = %d, %v overflow=%v, want 0 + overflow", n, err, overflow.Load())
	}
	if budget.rem.Load() != 0 {
		t.Errorf("budget after over-cap = %d, want 0", budget.rem.Load())
	}
	b2 := &byteBudget{}
	b2.rem.Store(10)
	boom := errors.New("sink boom")
	cw := cappedWriter{w: &shortErrWriter{accept: 2, err: boom}, budget: b2}
	// cappedWriter reports the sink-accepted count (written), per the
	// io.Writer contract; the unaccepted tail is refunded below.
	n, err := cw.Write([]byte("12345"))
	if n != 2 || !errors.Is(err, boom) {
		t.Fatalf("short sink write = %d, %v, want 2 (accepted) + sink error", n, err)
	}
	if got := b2.rem.Load(); got != 8 {
		t.Errorf("budget after short write = %d, want 8 (10 - 2 accepted, 3 refunded)", got)
	}
}

type shortErrWriter struct {
	accept int
	err    error
}

func (s *shortErrWriter) Write(p []byte) (int, error) {
	if s.accept >= len(p) {
		return len(p), nil
	}
	return s.accept, s.err
}
