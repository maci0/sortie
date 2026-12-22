package remote

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// Setup()/Run() return a copy so no caller can mutate the embedded bytes
// other uploaders share (remote.go): with the shared backing array, one
// launch's Vars-templating would corrupt every later upload. Mutating a
// returned slice must not change a later call, and the bytes must be the
// embedded scripts (shebang-led, multi-KiB, not an empty stub).
func TestSetupRunReturnCopies(t *testing.T) {
	t.Parallel()
	for name, get := range map[string]func() []byte{"Setup": Setup, "Run": Run} {
		first := get()
		if len(first) < 1024 || !bytes.HasPrefix(first, []byte("#!")) {
			t.Fatalf("%s() = %d bytes %q…, want embedded shebang script", name, len(first), first[:min(16, len(first))])
		}
		orig := append([]byte(nil), first...)
		for i := range first {
			first[i] = 'X'
		}
		second := get()
		if !bytes.Equal(second, orig) {
			t.Errorf("%s() shares its backing array: mutating a returned slice corrupted the next call", name)
		}
	}
	// The two scripts are different files: swapping the embeds shows up here.
	if bytes.Equal(Setup(), Run()) || !strings.Contains(string(Setup()), "Prepares the checkout") || !strings.Contains(string(Run()), "record its exit status") {
		t.Errorf("Setup()/Run() swapped or stubbed: setup head %q, run head %q", Setup()[:40], Run()[:40])
	}
	// On-disk source agrees (guards a stale embed directive pointing elsewhere).
	for name, path := range map[string]string{"Setup": "setup.sh", "Run": "run.sh"} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		get := map[string]func() []byte{"Setup": Setup, "Run": Run}[name]
		if !bytes.Equal(get(), b) {
			t.Errorf("%s() != %s on disk (%d vs %d bytes)", name, path, len(get()), len(b))
		}
	}
}
