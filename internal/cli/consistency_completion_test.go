package cli

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func TestCompletionFollowsCommandRules(t *testing.T) {
	a := &App{Store: session.Store{Dir: t.TempDir()}}
	const id = "1207-155553"
	if err := a.Store.Save(&session.Session{ID: id, Name: "worker", Backend: "ssh", Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		words, prefix string
		want          []string
	}{
		{"", "--o", []string{"--output"}},
		{"-o", "j", []string{"json"}},
		{"ps", "--so", []string{"--sort"}},
		{"list", "--so", []string{"--sort"}},
		{"ps --sort", "", []string{"backend", "created", "name", "profile"}},
		{"ps", "--sort=n", []string{"--sort=name"}},
		{"compose up", "--dry", []string{"--dry-run"}},
		{"logs worker", "--f", []string{"--follow"}},
		{"cache prune", "--y", []string{"--yes"}},
		{"cache", "--", nil},
		{"cache", "p", []string{"prune"}},
		{"compose", "--y", []string{"--yes"}},
		{"config", "--", []string{"--file"}},
		{"config view", "--", nil},
		{"batch stop", "--dry", []string{"--dry-run"}},
		{"batch --label a=b exec", "--", nil},
		{"run bench", "--", nil},
		{"ssh worker", "--", nil},
		{"exec worker", "--", nil},
		{"logs --", "--", nil},
		{"skill", "", []string{"install"}},
		{"help rendezvous", "", []string{"boot", "gitref", "ntfy", "tailcat", "tailnet"}},
		{"archive save", "wo", []string{"worker"}},
		{"archive save worker", "", nil},
		{"archive ls", "", nil},
		{"archive prune", "", nil},
		{"session export", "wo", []string{"worker"}},
		{"session import", "", nil},
		{"job logs render", "", nil},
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

func TestCompletionNamesShells(t *testing.T) {
	var out bytes.Buffer
	a := &App{Out: &out}
	if err := a.dispatch(t.Context(), []string{"completion", "--help"}); err != nil {
		t.Fatal(err)
	}
	err := a.dispatch(t.Context(), []string{"completion", "sh"})
	if !errors.As(err, new(usageError)) {
		t.Fatalf("error = %v, want a usage error", err)
	}
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		if !strings.Contains(out.String(), shell) || !strings.Contains(err.Error(), shell) {
			t.Errorf("help or error omits %s: %q", shell, err)
		}
	}
}
