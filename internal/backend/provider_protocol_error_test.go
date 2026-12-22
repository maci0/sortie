package backend

import (
	"context"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

// A plugin that breaks the stdout contract and also exits non-zero must
// report both. "exit status 1" alone sends the operator after the plugin's
// stderr while the invalid response, the actual cause, is dropped.
func TestProviderProtocolErrorSurvivesExitFailure(t *testing.T) {
	writeStubProvider(t, "badjson", `
printf 'not json\n'
echo "boot attempted" >&2
exit 1
`)
	b, err := New("provider", map[string]string{"provider": "badjson"})
	if err != nil {
		t.Fatal(err)
	}
	s := &session.Session{ID: "20261210-130003", Backend: "provider", Provider: "badjson"}
	err = b.Provision(context.Background(), s, Env{})
	if err == nil {
		t.Fatal("Provision succeeded on invalid JSON")
	}
	for _, want := range []string{"boot attempted", "exit status 1", "invalid JSON"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Provision err = %v, want %q kept", err, want)
		}
	}
}
