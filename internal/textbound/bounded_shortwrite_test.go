package textbound

import "testing"

// shortWriter accepts only the first two bytes of every write without
// erroring: an inner writer violating the io.Writer contract (n < len(p)
// with err == nil), which io.Copy turns into ErrShortWrite.
type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) { return min(2, len(p)), nil }

// Write must report the bytes the inner writer accepted. Reporting len(p)
// on a short write makes io.Copy believe the whole slice landed (no
// ErrShortWrite) and breaks the cap accounting (wrote grows past what the
// inner buffer holds), silently discarding the capture's tail.
func TestBoundedWriterShortWriteTruthfulCount(t *testing.T) {
	t.Parallel()
	w := NewBoundedWriter(shortWriter{}, 100)
	n, err := w.Write([]byte("hello"))
	if err == nil {
		t.Fatal("short inner write reported success; want ErrShortWrite")
	}
	if n != 2 {
		t.Errorf("n=%d, want 2 (bytes the inner writer accepted)", n)
	}
}
