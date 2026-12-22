package textbound

import (
	"io"
	"strings"
	"testing"
)

// TestDrainBodyBoundsRead pins DrainBody's bound: it consumes a short tail
// fully (so the connection pools) but stops at drainCapBytes on a runaway
// body.
func TestDrainBodyBoundsRead(t *testing.T) {
	t.Parallel()
	r := &countingDrainReader{r: strings.NewReader(strings.Repeat("x", 100))}
	DrainBody(r)
	if r.n != 100 {
		t.Fatalf("short tail: read %d, want 100", r.n)
	}
	r = &countingDrainReader{r: strings.NewReader(strings.Repeat("x", drainCapBytes+4096))}
	DrainBody(r)
	if r.n != drainCapBytes {
		t.Fatalf("runaway tail: read %d, want cap %d", r.n, drainCapBytes)
	}
}

type countingDrainReader struct {
	r io.Reader
	n int64
}

func (c *countingDrainReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}
