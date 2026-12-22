package textbound

import (
	"errors"
	"strings"
	"testing"
)

func TestReadSnippetDrainsBody(t *testing.T) {
	t.Parallel()
	body := strings.NewReader(strings.Repeat("x", 100000))
	got, err := readSnippet(body, 512)
	if err != nil {
		t.Fatalf("readSnippet err = %v, want nil for a clean drain", err)
	}
	if len(got) != 512 {
		t.Errorf("snippet = %d bytes, want 512", len(got))
	}
	if body.Len() != 0 {
		t.Errorf("undrained remainder = %d bytes, want 0 (connection reusable)", body.Len())
	}
}

type failingReader struct {
	data []byte
	err  error
}

func (r *failingReader) Read(p []byte) (int, error) {
	if len(r.data) > 0 {
		n := copy(p, r.data)
		r.data = r.data[n:]
		return n, nil
	}
	return 0, r.err
}

// A body that fails mid-read must surface that failure, not a silent short
// snippet: otherwise the status error's missing hint is undebuggable (was
// the server silent, or did the read die?).
func TestReadSnippetSurfacesReadError(t *testing.T) {
	t.Parallel()
	want := errors.New("connection reset")
	got, err := readSnippet(&failingReader{data: []byte("partial"), err: want}, 512)
	if !errors.Is(err, want) {
		t.Fatalf("readSnippet err = %v, want the reader's %v", err, want)
	}
	if string(got) != "partial" {
		t.Errorf("snippet = %q, want the bytes read before the failure", got)
	}
}
