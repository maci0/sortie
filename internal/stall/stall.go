// Package stall ends a transfer that stops moving, however long a moving one takes.
package stall

import (
	"context"
	"fmt"
	"io"
	"time"
)

// Watch cancels its context once limit passes without progress.
type Watch struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	timer  *time.Timer
	limit  time.Duration
}

// stalledError wraps DeadlineExceeded: Canceled would read as the user's Ctrl-C.
type stalledError struct{ limit time.Duration }

func (e stalledError) Error() string { return fmt.Sprintf("no progress for %v", e.limit) }
func (e stalledError) Unwrap() error { return context.DeadlineExceeded }

// New starts a Watch and returns the context to run the transfer under. The caller must Stop it.
func New(parent context.Context, limit time.Duration) (*Watch, context.Context) {
	ctx, cancel := context.WithCancelCause(parent)
	w := &Watch{ctx: ctx, cancel: cancel, limit: limit}
	w.timer = time.AfterFunc(limit, func() { cancel(stalledError{limit}) })
	return w, ctx
}

// Stop releases the Watch and cancels its context.
func (w *Watch) Stop() {
	w.timer.Stop()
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
		r.w.timer.Stop()
	} else if n > 0 {
		r.w.timer.Reset(r.w.limit)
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
		w.w.timer.Reset(w.w.limit)
	}
	return w.dst.Write(p)
}
