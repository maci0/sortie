package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/session"
)

// Session Args are free-form gauntlet flags/values that may carry personal data
// (paths, prompts, names), so ls does not print them; they stay only in the
// 0600 session file.
func TestListOmitsArgs(t *testing.T) {
	dir := t.TempDir()
	st := session.Store{Dir: dir}
	s := &session.Session{
		ID: "1207-155553", Backend: "ssh", Transport: session.TransportSSH, Addr: "127.0.0.1:1",
		Repo: "o/r", Branch: "main", Dir: "/repos/r", Workdir: "~/.sortie/1207-155553/r",
		Args:    []string{"--once", "--note", "Jane Q Public jane.qpublic@example.com /home/janeq/private-project"},
		Created: time.Now(),
	}
	if err := st.Save(s); err != nil {
		t.Fatal(err)
	}
	out, errb := &bytes.Buffer{}, &bytes.Buffer{}
	app := &App{Out: out, Err: errb, Store: st}
	if err := app.list(context.Background(), "ls"); err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"Jane Q Public", "jane.qpublic@example.com", "/home/janeq", "--note", "ARGS"} {
		if strings.Contains(out.String(), leak) {
			t.Errorf("ls output contains %q (args printed):\n%s", leak, out.String())
		}
	}
	if !strings.Contains(out.String(), s.ID) || !strings.Contains(out.String(), "o/r@main") {
		t.Errorf("ls output lost session identity:\n%s", out.String())
	}
	// Args stay persisted: rm/pull key off the session file, which the
	// operator owns.
	if _, err := os.Stat(filepath.Join(dir, s.ID+".json")); err != nil {
		t.Errorf("session file missing after list: %v", err)
	}
}

// doctor's usage error names the problem without echoing the free-form gauntlet
// values the operator typed.
func TestDoctorUsageOmitsGauntletValues(t *testing.T) {
	app := &App{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
	err := app.doctor(context.Background(), []string{"--note", "Jane Q Public jane@example.com"})
	if err == nil {
		t.Fatal("doctor with gauntlet flags succeeded")
	}
	if strings.Contains(err.Error(), "Jane") || strings.Contains(err.Error(), "jane@example.com") {
		t.Errorf("doctor error echoes gauntlet values: %v", err)
	}
	if !strings.Contains(err.Error(), "unknown flag --note (see sortie doctor --help)") {
		t.Errorf("doctor error lost its guidance: %v", err)
	}
}

// No dispatch/FlagSet usage error echoes free-form argv (doctor's rule).
func TestUsageErrorsOmitArgv(t *testing.T) {
	const secret = "Jane Q Public jane.qpublic@example.com"
	app := &App{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
	cases := [][]string{
		{"ls", secret, secret},
		{"ls", "--note", secret},
		{"version", secret},
		{"version", "--note", secret},
		{"attach", secret, secret},
		{"attach", "--note", secret},
		{"help", secret, secret},
		{"help", "--note", secret},
		{"help", secret},
		{"wait", secret, secret},
		{"wait", "not-an-id!"},
		{"rm", secret, secret},
		{"rm", "not-an-id!"},
		{"update", secret},
		{"ssh", "--note", secret},
	}
	for _, args := range cases {
		err := app.dispatch(context.Background(), args)
		if err == nil {
			t.Errorf("dispatch %v succeeded, want usage error", args)
			continue
		}
		if strings.Contains(err.Error(), "Jane") || strings.Contains(err.Error(), "jane.qpublic@example.com") || strings.Contains(err.Error(), "not-an-id") {
			t.Errorf("dispatch %v error echoes argv: %v", args, err)
		}
	}
}

// Rejecting a corrupt/manipulated session file names the field problem without
// echoing stored values (Dir names the user; User/Addr are peer-supplied).
func TestSessionValidateOmitsStoredFields(t *testing.T) {
	st := session.Store{Dir: t.TempDir()}
	s := &session.Session{
		ID: "1207-155553", Backend: "ssh", Transport: session.TransportSSH,
		Addr: "jane.qpublic@weird host:22", Repo: "o/r", Branch: "main",
		Dir: "relative/janeq/private", Workdir: "~/.sortie/x",
	}
	err := st.Save(s)
	if err == nil {
		t.Fatal("Save accepted invalid session")
	}
	for _, leak := range []string{"janeq", "jane.qpublic", "relative/janeq/private", "weird host"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("validate error echoes stored field %q: %v", leak, err)
		}
	}
	good := &session.Session{
		ID: "1207-155554", Backend: "ssh", Transport: session.TransportSSH, Addr: "127.0.0.1:22",
		Repo: "o/r", Branch: "main", Dir: "/repos/r", Workdir: "~/.sortie/1207-155554/r",
	}
	if err := st.Save(good); err != nil {
		t.Errorf("Save rejected valid session: %v", err)
	}
}

// ls shows the versions recorded at launch, and n/a for a session from
// before they were recorded.
func TestListShowsVersions(t *testing.T) {
	st := session.Store{Dir: t.TempDir()}
	for _, s := range []*session.Session{
		{ID: "1207-155553", Backend: "ssh", Repo: "o/r", Branch: "main", Created: time.Now(),
			SortieVersion: "0.6.0", GauntletVersion: "v1.54.1", MicroagentVersion: "v0.9.2"},
		{ID: "1207-155554", Backend: "ssh", Repo: "o/old", Branch: "main", Created: time.Now()},
	} {
		if err := st.Save(s); err != nil {
			t.Fatal(err)
		}
	}
	out := &bytes.Buffer{}
	if err := (&App{Out: out, Err: &bytes.Buffer{}, Store: st}).list(context.Background(), "ls"); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out.String(), "\n")
	if f := strings.Fields(lines[0]); strings.Join(f[len(f)-3:], " ") != "SORTIE GAUNTLET MICROAGENT" {
		t.Errorf("header = %q", lines[0])
	}
	for _, l := range lines {
		f := strings.Fields(l)
		switch {
		case strings.HasPrefix(l, "1207-155553"):
			if got := strings.Join(f[len(f)-3:], " "); got != "0.6.0 v1.54.1 v0.9.2" {
				t.Errorf("versions = %q, line %q", got, l)
			}
		case strings.HasPrefix(l, "1207-155554"):
			if got := strings.Join(f[len(f)-3:], " "); got != "n/a n/a n/a" {
				t.Errorf("legacy versions = %q, line %q", got, l)
			}
		}
	}
}
