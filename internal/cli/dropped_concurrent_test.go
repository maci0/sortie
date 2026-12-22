package cli

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Two concurrent --force evidence writes to one path leave one whole record,
// never an interleave (as two in-place truncating writes at independent offsets
// would).
func TestWriteDroppedWorkConcurrentWhole(t *testing.T) {
	dir := t.TempDir()
	a := strings.Repeat("a", 4096)
	b := strings.Repeat("b", 4096)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := writeDroppedWorkAt(dir, "20261207-150405", a, time.Time{}); err != nil {
				t.Error(err)
			}
		})
		wg.Go(func() {
			if err := writeDroppedWorkAt(dir, "20261207-150405", b, time.Time{}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	got, err := os.ReadFile(filepath.Join(dir, "20261207-150405.dropped"))
	if err != nil {
		t.Fatal(err)
	}
	s := strings.TrimSuffix(string(got), "\n")
	if s != a && s != b {
		t.Errorf("dropped evidence is neither whole record (%d bytes, prefix %.40q)", len(s), s)
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("temp evidence left behind: %s", e.Name())
		}
	}
}
