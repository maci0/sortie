// Package held keeps output that nobody reads yet.
package held

import (
	"errors"
	"io"
	"sync"
)

// Writer keeps up to max bytes until Release.
type Writer struct {
	max  int
	some chan struct{}
	mu   sync.Mutex
	buf  []byte
	to   io.Writer
}

func New(max int) *Writer { return &Writer{max: max, some: make(chan struct{})} }

// Some closes once there is output.
func (w *Writer) Some() <-chan struct{} { return w.some }

var errFull = errors.New("too much output that nobody reads")

func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.to != nil {
		return w.to.Write(p)
	}
	if len(p) > w.max-len(w.buf) {
		return 0, errFull
	}
	if len(w.buf) == 0 && len(p) > 0 {
		close(w.some)
	}
	w.buf = append(w.buf, p...)
	return len(p), nil
}

// Release passes what was kept and every later write to another writer.
func (w *Writer) Release(to io.Writer) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.to = to
	_, err := to.Write(w.buf)
	w.buf = nil
	return err
}
