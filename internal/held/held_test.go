package held

import (
	"errors"
	"strings"
	"testing"
)

func TestWriter(t *testing.T) {
	w := New(5)
	select {
	case <-w.Some():
		t.Fatal("tells of output before there is any")
	default:
	}
	for _, s := range []string{"ab", "", "cde"} {
		if n, err := w.Write([]byte(s)); n != len(s) || err != nil {
			t.Fatalf("%q: %d, %v", s, n, err)
		}
	}
	<-w.Some()
	if n, err := w.Write([]byte("f")); n != 0 || err == nil {
		t.Errorf("beyond the limit: %d, %v", n, err)
	}
	var to strings.Builder
	if err := w.Release(&to); err != nil || to.String() != "abcde" {
		t.Fatalf("%q, %v", &to, err)
	}
	if _, err := w.Write([]byte("and more than before")); err != nil || to.String() != "abcdeand more than before" {
		t.Errorf("%q, %v", &to, err)
	}
}

type broken struct{ error }

func (b broken) Write([]byte) (int, error) { return 0, b.error }

func TestReleaseToAFailedWriter(t *testing.T) {
	gone := errors.New("gone")
	w := New(5)
	_, _ = w.Write([]byte("a"))
	if err := w.Release(broken{gone}); !errors.Is(err, gone) {
		t.Errorf("%v", err)
	}
	if _, err := w.Write([]byte("b")); !errors.Is(err, gone) {
		t.Errorf("%v", err)
	}
}
