package vm

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// errReader fails after one chunk, simulating a broken upload stream.
type errReader struct{ done bool }

func (r *errReader) Read(p []byte) (int, error) {
	if !r.done {
		r.done = true
		copy(p, "partial")
		return 7, nil
	}
	return 0, errors.New("boom")
}

func TestUploadFailureCleansTemp(t *testing.T) {
	srv, s := setup(t)
	v, err := Dial(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	if err := v.UploadCtx(context.Background(), "~/x/y", 0o600, &errReader{}); err == nil {
		t.Fatal("upload with failing reader succeeded")
	}
	if left, err := filepath.Glob(filepath.Join(srv.Home, "x/y.sortie-upload-*")); err != nil || len(left) != 0 {
		t.Fatalf("temp upload left behind: %v, %v", left, err)
	}
	// A clean upload still works and leaves no temp.
	if err := v.UploadCtx(context.Background(), "~/x/z", 0o600, strings.NewReader("ok")); err != nil {
		t.Fatal(err)
	}
	if left, err := filepath.Glob(filepath.Join(srv.Home, "x/z.sortie-upload-*")); err != nil || len(left) != 0 {
		t.Fatalf("clean upload left temp: %v, %v", left, err)
	}
}
