package cli

import (
	"bytes"
	"errors"
	"fmt"
	"sync"
	"testing"
)

// SSH copies stdout/stderr from separate goroutines onto one sink, and
// resumeWhile writes Err from its loop goroutine while streamCmd copies;
// errWriter/writeErrLocked must serialize a non-goroutine-safe sink
// (bytes.Buffer) under -race.
func TestConcurrentErrWriter(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	a := &App{Out: &bytes.Buffer{}, Err: &buf}
	w := a.errWriter()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for j := range 100 {
				_, _ = fmt.Fprintf(w, "x%d-%d\n", i, j)
				a.writeErrLocked(fmt.Sprintf("y%d-%d\n", i, j))
			}
		})
	}
	wg.Wait()
	// 800 x-lines + 800 y-lines of varying length: count lines, not bytes.
	if n := bytes.Count(buf.Bytes(), []byte("\n")); n != 1600 {
		t.Errorf("lines = %d, want 1600 intact lines", n)
	}
}

// writeErrLocked is reached from resumeWhile's goroutine, where a panic ends
// the process; an App with no Err (which errWriter discards) must discard the
// warning too.
func TestConcurrentErrWriterNilSink(t *testing.T) {
	t.Parallel()
	a := &App{Out: &bytes.Buffer{}}
	a.writeErrLocked("==> agent resumed\n")
	a.step("connecting %s", "x")
	a.reconnecting(errors.New("lost"))
}

// attach/ssh run resumeWhile (its loop goroutine writes Err under writeMu)
// beside vm.Attach's reconnecting callback; reconnecting/step must take the
// same lock, else they race a non-goroutine-safe sink and interleave notices
// under -race.
func TestConcurrentReconnectNotice(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	a := &App{Out: &bytes.Buffer{}, Err: &buf}
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 100 {
			a.writeErrLocked("==> agent resumed\n")
		}
	})
	wg.Go(func() {
		for range 100 {
			a.reconnecting(errors.New("lost"))
			a.step("connecting %s", "x")
		}
	})
	wg.Wait()
	if n := bytes.Count(buf.Bytes(), []byte("reconnecting")); n != 100 {
		t.Errorf("reconnecting notices = %d, want 100 intact", n)
	}
}
