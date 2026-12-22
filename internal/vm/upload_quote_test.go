package vm

import (
	"context"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/remote"
)

func TestUploadPathQuotes(t *testing.T) {
	// Upload quotes via remote.Path (the one shell-quoting owner); pin only the prefix
	// Upload relies on, plus the injection case.
	for path, wantPrefix := range map[string]string{
		"~/x":             `"$HOME"/`,
		"~/a'b; rm -rf ~": `"$HOME"/`,
		"/plain path/f":   `'`,
	} {
		q := remote.Path(path)
		if !strings.HasPrefix(q, wantPrefix) {
			t.Errorf("remote.Path(%q) = %q, want prefix %q", path, q, wantPrefix)
		}
	}
	// an injected separator must be inside the single quotes, not a command boundary
	if q := remote.Path("~/a'; touch pwned; echo 'x"); strings.Contains(q, "'; touch") && !strings.Contains(q, `'\''`) {
		t.Errorf("shell metacharacters not escaped in %q", q)
	}
	// end to end via the test SSH server: a path with a space and quote lands as one file
	_, s := setup(t)
	v, err := Dial(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	if err := v.UploadCtx(context.Background(), "~/a b'c", 0o600, strings.NewReader("ok")); err != nil {
		t.Fatalf("Upload quoted path: %v", err)
	}
}
