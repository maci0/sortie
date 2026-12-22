package ntfy

import (
	"io"
	"strings"
	"testing"
)

// A short or erroring entropy reader makes NewTopicFrom error, never degrade
// to an all- or partly-zero topic. The topic is the only secret guarding the
// tailcat address report (THREAT_MODEL T2): sortie-000...0 is guessable,
// letting anyone post a fake address ahead of the VM. topic_test.go covers
// only short bytes readers; this pins a failing reader.
func TestNewTopicFromShortReader(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		r    io.Reader
	}{
		{"empty", strings.NewReader("")},
		{"short-4", io.LimitReader(strings.NewReader("abcd"), 4)},
		{"failing", &failAfter{N: 4}},
	} {
		got, err := NewTopicFrom(tc.r)
		if err == nil || got != "" {
			t.Errorf("NewTopicFrom(%s) = %q, err %v; want error and no topic on insufficient entropy", tc.name, got, err)
		}
	}
	// Full-entropy reader still works.
	got, err := NewTopicFrom(strings.NewReader(strings.Repeat("x", 32)))
	if err != nil || len(got) != len("sortie-")+32 {
		t.Errorf("full-read topic = %q len %d err %v", got, len(got), err)
	}
}

type failAfter struct{ N int }

func (f *failAfter) Read(p []byte) (int, error) {
	if f.N <= 0 {
		return 0, io.ErrUnexpectedEOF
	}
	k := min(f.N, len(p))
	for i := range k {
		p[i] = 0xab
	}
	f.N -= k
	return k, nil
}
