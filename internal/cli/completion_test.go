package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func TestDynamicCompletionCandidates(t *testing.T) {
	contextConfigFile(t, "contexts: {lab: {backend: ssh}, pool: {backend: provider}}")
	a := &App{Store: session.Store{Dir: t.TempDir()}}
	const id = "1207-155553"
	if err := a.Store.Save(&session.Session{ID: id, Name: "worker", Backend: "ssh", Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		words  string
		prefix string
		want   []string
	}{
		{"--output=json", "conte", []string{"context"}},
		{"-o json logs --follow=false", "wo", []string{"worker"}},
		{"rm --dry-run", "1207", []string{id}},
		{"keepalive --interval 1m " + id, "wo", []string{"worker"}},
		{"exec", "", []string{id, "worker"}},
		{"exec -i", "wo", []string{"worker"}},
		{"ssh", "", []string{id, "worker"}},
		{"exec worker --", "wo", nil},
		{"context", "u", []string{"use"}},
		{"context use", "l", []string{"lab"}},
		{"context show", "p", []string{"pool"}},
		{"context ls", "", nil},
		{"run --backend ssh --host lab", "ben", []string{"bench"}},
		{"run --", "ben", []string{"bench"}},
		{"run bench", "shell", nil},
		{"run", "--backend=pr", []string{"--backend=provider"}},
		{"run --backend", "s", []string{"ssh"}},
		{"doctor", "--profile=geek", []string{"--profile=geekbench"}},
		{"help backend", "gr", []string{"grok"}},
		{"help profile", "ben", []string{"bench"}},
		{"config", "v", []string{"validate", "view"}},
	} {
		t.Run(tc.words+"/"+tc.prefix, func(t *testing.T) {
			var out bytes.Buffer
			a.Out = &out
			args := append([]string{"completion", "candidates", "--", ":" + tc.prefix}, strings.Fields(tc.words)...)
			if err := a.dispatch(t.Context(), args); err != nil {
				t.Fatal(err)
			}
			if got := strings.Fields(out.String()); !slices.Equal(got, tc.want) {
				t.Fatalf("candidates = %q, want %q", got, tc.want)
			}
		})
	}
}

// A record another Sortie version wrote, with a field this one refuses, hides no other session.
func TestUnreadableRecordKeepsTheRest(t *testing.T) {
	store := session.Store{Dir: t.TempDir()}
	record := func(id, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(store.Dir, id+".json"), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const newer = "1207-155554"
	record(newer, `{"id":"`+newer+`","backend":"ssh","field_of_a_newer_version":"x"}`)
	commands := [][]string{{"completion", "sessions"}, {"completion", "candidates", "--", ":", "logs"}, {"completion", "candidates", "--", ":", "cp"}, {"info"}, {"-o", "json", "info"}}
	for _, args := range commands {
		if out, stderr, code := runJSON(t, store, args...); code != 1 || out != "" || !strings.Contains(stderr, newer) {
			t.Errorf("%q without a readable record: exit %d, stdout %q, stderr %q", args, code, out, stderr)
		}
	}
	if err := store.Save(&session.Session{ID: "1207-155553", Name: "worker", Backend: "ssh", Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"1207-155553\nworker\n", "1207-155553\nworker\n", "1207-155553:\nworker:\n", "\nSessions: 1\n", `"sessions":1,`} {
		out, stderr, code := runJSON(t, store, commands[i]...)
		if code != 0 || !strings.Contains(out, want) || !strings.HasPrefix(stderr, "warning: session "+newer) || strings.Count(stderr, "\n") != 1 {
			t.Errorf("%q: exit %d, stdout %q, stderr %q, want %q and one warning", commands[i], code, out, stderr, want)
		}
	}
}
