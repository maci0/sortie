package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

func TestWaitGoneAndBadInterval(t *testing.T) {
	f := newFixture(t)
	if err := os.Remove(filepath.Join(f.remoteD, "exit-code")); err != nil {
		t.Fatal(err)
	}
	if err := f.run("wait", "--interval", "10ms", f.s.ID); err == nil || !strings.Contains(err.Error(), "no run on the machine") {
		t.Errorf("wait gone = %v, want no-run refusal", err)
	}
	if err := f.run("wait", "--interval", "0s", f.s.ID); err == nil || !strings.Contains(err.Error(), "positive") {
		t.Errorf("wait --interval 0s = %v, want positive refusal", err)
	}
	if err := f.run("wait", "--interval", "-1s", f.s.ID); err == nil || !strings.Contains(err.Error(), "positive") {
		t.Errorf("wait --interval -1s = %v, want positive refusal", err)
	}
}

// wait parses the remote-controlled exit-code file into its own exit status. A
// non-numeric value must error (not poll forever), and so must 256: os.Exit
// truncates it to 0, passing a failed run.
func TestWaitRejectsCorruptExitCode(t *testing.T) {
	for _, body := range []string{"bogus\n", "256\n", "-1\n"} {
		f := newFixture(t)
		if err := os.WriteFile(filepath.Join(f.remoteD, "exit-code"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		// Virtual sleep: a regression that polls instead of refusing fails
		// fast (cancelled ctx), not hang the suite.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		fakeSleep(t, f.app, func(context.Context, time.Duration) error { return context.Canceled })
		if err := f.app.dispatch(ctx, []string{"wait", "--interval", "1ms", f.s.ID}); err == nil {
			t.Errorf("wait with exit-code %q succeeded, want refusal", body)
		}
	}
}

func TestRemoveAllAndArgConflict(t *testing.T) {
	f := newFixture(t)
	if err := f.run("rm", "--all", f.s.ID); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Errorf("rm --all + ID = %v, want conflict refusal", err)
	}
	if err := f.run("rm", "--force", "--all"); err != nil {
		t.Fatalf("rm --force --all: %v", err)
	}
	if f.app.Store.Exists(f.s.ID) {
		t.Error("rm --all kept the session")
	}
}

// A template sees an absent field as empty: if is false for it, and eq compares it.
func TestListFormatAbsentFields(t *testing.T) {
	a := &App{Store: session.Store{Dir: t.TempDir()}, Err: io.Discard}
	for _, s := range []*session.Session{
		{ID: "1207-150000", Backend: "ssh", Transport: session.TransportSSH, Addr: "127.0.0.1:1", Profile: "bench"},
		{ID: "1207-150001", Backend: "ssh", Transport: session.TransportSSH, Addr: "127.0.0.1:1", Profile: "bench", Name: "worker"},
	} {
		if err := a.Store.SaveNew(s); err != nil {
			t.Fatal(err)
		}
	}
	for format, want := range map[string]string{
		"{{.ID}}{{if .Name}} named ({{.Name}}){{end}}":        "1207-150000\n1207-150001 named (worker)\n",
		`{{if eq .Name "worker"}}yes{{else}}no{{end}}`:        "no\nyes\n",
		"[{{.Name}}{{.Repo}}{{.GauntletVersion}}]{{.Host}}":   "[]127.0.0.1:1\n[worker]127.0.0.1:1\n",
		"{{with .Repo}}{{.}}{{else}}-{{end}} {{len .Labels}}": "- 0\n- 0\n",
	} {
		var out bytes.Buffer
		a.Out = &out
		if err := a.dispatch(t.Context(), []string{"ls", "--sort", "name", "--format", format}); err != nil || out.String() != want {
			t.Errorf("%s wrote %q, %v; want %q", format, out.String(), err, want)
		}
	}
}
