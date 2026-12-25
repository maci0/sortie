package stall

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const limit = time.Minute

// slowReader takes gap before each one-byte read, then reports EOF.
type slowReader struct {
	gap  time.Duration
	left int
}

func (r *slowReader) Read(p []byte) (int, error) {
	if r.left == 0 {
		return 0, io.EOF
	}
	r.left--
	time.Sleep(r.gap)
	p[0] = 'x'
	return 1, nil
}

func TestSlowTransferOutlivesLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, ctx := New(t.Context(), limit)
		defer w.Stop()
		if n, err := io.Copy(io.Discard, w.Reader(&slowReader{limit - time.Second, 100})); n != 100 || err != nil {
			t.Fatalf("copy = %d, %v", n, err)
		}
		// The peer's work after EOF is not a stall.
		time.Sleep(10 * limit)
		synctest.Wait()
		if ctx.Err() != nil {
			t.Fatalf("cancelled: %v", context.Cause(ctx))
		}
	})
}

func TestWriterCountsAsProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, ctx := New(t.Context(), limit)
		defer w.Stop()
		var sb strings.Builder
		if _, err := io.Copy(w.Writer(&sb), &slowReader{limit - time.Second, 10}); err != nil || sb.Len() != 10 {
			t.Fatalf("wrote %d, %v", sb.Len(), err)
		}
		if ctx.Err() != nil {
			t.Fatalf("cancelled: %v", context.Cause(ctx))
		}
		time.Sleep(limit)
		synctest.Wait()
		if ctx.Err() == nil {
			t.Fatal("silence after the last write did not cancel")
		}
	})
}

func TestStallIsATimeoutNotACancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, ctx := New(t.Context(), limit)
		defer w.Stop()
		<-ctx.Done()
		err := w.Err(errors.Join(errors.New("connection closed"), ctx.Err()))
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || err.Error() != "no progress for 1m0s" {
			t.Fatalf("err = %v", err)
		}
		if w.Err(nil) != nil {
			t.Fatal("a finished transfer reported a stall")
		}
	})
}

func TestCallerCancelStaysCanceled(t *testing.T) {
	parent, cancel := context.WithCancel(t.Context())
	w, ctx := New(parent, limit)
	defer w.Stop()
	cancel()
	<-ctx.Done()
	if err := w.Err(ctx.Err()); !errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}

func TestStopDoesNotResurrectTimer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, ctx := New(t.Context(), limit)
		w.Stop()
		var buf [4]byte
		_, _ = w.Reader(strings.NewReader("abcd")).Read(buf[:])
		_, _ = w.Writer(io.Discard).Write(buf[:])
		time.Sleep(10 * limit)
		synctest.Wait()
		if cause := context.Cause(ctx); !errors.Is(cause, context.Canceled) {
			t.Fatalf("cause = %v, want context.Canceled", cause)
		}
		w.mu.Lock()
		stopped := w.stopped
		w.mu.Unlock()
		if !stopped {
			t.Fatal("timer state resurrected after Stop")
		}
	})
}

func BenchmarkProgressChunk(b *testing.B) {
	w, _ := New(b.Context(), time.Hour)
	defer w.Stop()
	wr := w.Writer(io.Discard)
	chunk := make([]byte, 32<<10)
	b.SetBytes(int64(len(chunk)))
	for b.Loop() {
		if _, err := wr.Write(chunk); err != nil {
			b.Fatal(err)
		}
	}
}
