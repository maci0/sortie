// Package stall ends a transfer that stops moving, however long a moving one takes.
package stall

import (
	"context"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// Watch cancels its context once limit passes without progress.
type Watch struct {
	ctx          context.Context
	cancel       context.CancelCauseFunc
	limit        time.Duration
	start        time.Time
	lastProgress atomic.Int64 // elapsed nanoseconds since start

	mu      sync.Mutex
	timer   *time.Timer
	stopped bool
}

// stalledError wraps DeadlineExceeded: Canceled would read as the user's Ctrl-C.
type stalledError struct{ limit time.Duration }

func (e stalledError) Error() string { return fmt.Sprintf("no progress for %v", e.limit) }
func (e stalledError) Unwrap() error { return context.DeadlineExceeded }

// New starts a Watch and returns the context to run the transfer under. The caller must Stop it.
func New(parent context.Context, limit time.Duration) (*Watch, context.Context) {
	ctx, cancel := context.WithCancelCause(parent)
	w := &Watch{ctx: ctx, cancel: cancel, limit: limit, start: time.Now()}
	w.mu.Lock()
	w.timer = time.AfterFunc(limit, w.onTimer)
	w.mu.Unlock()
	return w, ctx
}

func (w *Watch) onTimer() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped {
		return
	}
	elapsed := time.Since(w.start) - time.Duration(w.lastProgress.Load())
	if remaining := w.limit - elapsed; remaining > 0 {
		w.timer.Reset(remaining)
		return
	}
	w.stopped = true
	w.cancel(stalledError{w.limit})
}

func (w *Watch) stopTimer() {
	w.mu.Lock()
	if !w.stopped {
		w.stopped = true
		w.timer.Stop()
	}
	w.mu.Unlock()
}

func (w *Watch) progress() {
	w.lastProgress.Store(int64(time.Since(w.start)))
}

// Stop releases the Watch and cancels its context.
func (w *Watch) Stop() {
	w.stopTimer()
	w.cancel(context.Canceled)
}

// Err returns the stall when it ended the context, else err. A transfer that finished anyway stays nil.
func (w *Watch) Err(err error) error {
	if cause, ok := context.Cause(w.ctx).(stalledError); ok && err != nil {
		return cause
	}
	return err
}

// Reader counts each read from r as progress. EOF or an error ends the watch: what the peer does
// after the last byte (fsync, rename) grows with the size and shows no progress.
func (w *Watch) Reader(r io.Reader) io.Reader { return reader{w, r} }

// reader hides any WriteTo, so io.Copy reads in small pieces.
type reader struct {
	w *Watch
	r io.Reader
}

func (r reader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if err != nil {
		r.w.stopTimer()
	} else if n > 0 {
		r.w.progress()
	}
	return n, err
}

// Writer counts each write to dst as progress.
func (w *Watch) Writer(dst io.Writer) io.Writer { return writer{w, dst} }

type writer struct {
	w   *Watch
	dst io.Writer
}

func (w writer) Write(p []byte) (int, error) {
	if len(p) > 0 {
		w.w.progress()
	}
	return w.dst.Write(p)
}
