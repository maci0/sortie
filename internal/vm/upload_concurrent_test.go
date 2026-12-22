package vm

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// barrierReader hands out chunk copies of data, pausing after the first chunk
// until release closes, so two uploads to one destination overlap mid-stream.
type barrierReader struct {
	data    []byte
	off     int
	started chan struct{}
	release <-chan struct{}
	once    sync.Once
}

func (r *barrierReader) Read(p []byte) (int, error) {
	if r.off >= len(r.data) {
		return 0, io.EOF
	}
	if r.off == 0 {
		r.once.Do(func() { close(r.started) })
		<-r.release
	}
	end := min(len(r.data), r.off+4096)
	n := copy(p, r.data[r.off:end])
	r.off += n
	return n, nil
}

// Two uploads racing to one destination (a retried install, or a
// double-launched sortie) must not corrupt each other through a shared temp
// file: both succeed, the destination holds exactly one whole upload, and no
// temp files remain.
func TestConcurrentUploadSamePath(t *testing.T) {
	srv, s := setup(t)
	v, err := Dial(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	dataA := bytes.Repeat([]byte("A"), 64<<10)
	dataB := bytes.Repeat([]byte("B"), 64<<10)
	release := make(chan struct{})
	readers := []*barrierReader{
		{data: dataA, started: make(chan struct{}), release: release},
		{data: dataB, started: make(chan struct{}), release: release},
	}
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i, r := range readers {
		wg.Go(func() { errs[i] = v.UploadCtx(context.Background(), "~/x/f", 0o600, r) })
	}
	for _, r := range readers {
		<-r.started
	}
	time.Sleep(50 * time.Millisecond) // both cats are mid-stream now
	close(release)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent upload %d: %v", i, err)
		}
	}
	got, err := os.ReadFile(filepath.Join(srv.Home, "x/f"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, dataA) && !bytes.Equal(got, dataB) {
		t.Fatalf("destination is a mix of both uploads (%d bytes)", len(got))
	}
	ents, _ := os.ReadDir(filepath.Join(srv.Home, "x"))
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".sortie-tmp") || strings.Contains(e.Name(), ".sortie-upload-") {
			t.Errorf("temp upload left behind: %s", e.Name())
		}
	}
}
