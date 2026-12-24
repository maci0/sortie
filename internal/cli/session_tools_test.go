package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
)

func TestRenameSession(t *testing.T) {
	var out bytes.Buffer
	a := &App{Out: &out, Err: &bytes.Buffer{}, Store: session.Store{Dir: t.TempDir()}}
	s := &session.Session{ID: "0101-010100", Name: "worker", Backend: "ssh", Labels: []string{"role=demo"}}
	other := &session.Session{ID: "0101-010101", Name: "occupied", Backend: "ssh"}
	for _, s := range []*session.Session{s, other} {
		if err := a.Store.SaveNew(s); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.dispatch(t.Context(), []string{"rename", s.Name, other.Name}); err == nil {
		t.Fatal("rename accepted a duplicate name")
	}
	if err := a.dispatch(t.Context(), []string{"-o", "json", "rename", s.ID, "renderer"}); err != nil {
		t.Fatal(err)
	}
	var result map[string]string
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result["id"] != s.ID || result["name"] != "renderer" {
		t.Fatalf("rename output = %v, %v", result, err)
	}
	got, err := a.Store.Named("renderer")
	if err != nil || got == nil || got.ID != s.ID || !slices.Equal(got.Labels, s.Labels) {
		t.Fatalf("renamed session = %+v, %v", got, err)
	}
	if old, err := a.Store.Named(s.Name); err != nil || old != nil {
		t.Fatalf("old name still resolves: %+v, %v", old, err)
	}
}

func TestDiffSession(t *testing.T) {
	a, s, out := streamCmdFixture(t)
	s.Repo = "example/project"
	s.Workdir = "~/.sortie/" + s.ID + "/project"
	dir := remote.Path(s.Workdir)
	setup := "mkdir -p " + dir + " && cd " + dir + ` &&
git init -q &&
printf 'before\n' > tracked &&
git add tracked &&
git -c user.name=Test -c user.email=test@example.invalid -c commit.gpgsign=false commit -qm base &&
git rev-parse HEAD &&
git config diff.external false &&
printf 'after\n' > tracked &&
printf 'ignored\n' > untracked`
	if err := a.streamCmd(t.Context(), s, setup); err != nil {
		t.Fatal(err)
	}
	s.Base = strings.TrimSpace(out.String())
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := a.dispatch(t.Context(), []string{"diff", s.ID}); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, "-before\n+after\n") || strings.Contains(got, "untracked") {
		t.Fatalf("diff output = %q", got)
	}
}

func TestTopSession(t *testing.T) {
	a, s, out := streamCmdFixture(t)
	if err := a.Store.SaveNew(s); err != nil {
		t.Fatal(err)
	}
	if err := a.dispatch(t.Context(), []string{"top", s.ID}); err != nil {
		t.Fatal(err)
	}
	header, _, _ := strings.Cut(out.String(), "\n")
	if got := strings.Join(strings.Fields(header), " "); got != "PID USER %CPU %MEM COMMAND" && got != "PID USER %CPU %MEM COMM" { // macOS
		t.Fatalf("top header = %q", header)
	}
}

// Only the Linux ps has --sort. The BusyBox ps has neither -r nor percentages.
func TestTopWithOtherPS(t *testing.T) {
	busybox, _ := exec.LookPath("busybox")
	for _, tc := range []struct{ name, ps, want string }{
		{"BSD", `case "$*" in *--*) echo "ps: illegal option -- -" >&2; exit 1 ;; esac; echo "$@"`, "-Aro pid,user,pcpu,pmem,comm"},
		{"BusyBox", "exec " + busybox + ` ps "$@"`, "PID USER TIME VSZ COMMAND"},
		{"BusyBox of Debian", `case "$*" in *time*) echo "ps: bad -o argument 'time'" >&2; exit 1 ;; esac; exec ` + busybox + ` ps "$@"`, "PID USER VSZ COMMAND"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name != "BSD" && busybox == "" {
				t.Skip("needs busybox")
			}
			if tc.name == "BusyBox" && exec.Command(busybox, "ps", "-o", "time").Run() != nil {
				t.Skip("this busybox has no time column")
			}
			a, s, out := streamCmdFixture(t)
			if err := a.Store.SaveNew(s); err != nil {
				t.Fatal(err)
			}
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "ps"), []byte("#!/bin/sh\n"+tc.ps+"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			errOut := &bytes.Buffer{}
			a.Err = errOut
			if err := a.dispatch(t.Context(), []string{"top", s.ID}); err != nil {
				t.Errorf("top: %v", err)
			}
			header, _, _ := strings.Cut(out.String(), "\n")
			if got := strings.Join(strings.Fields(header), " "); got != tc.want || errOut.Len() != 0 {
				t.Errorf("top printed %q and the error %q, want %q", header, errOut, tc.want)
			}
		})
	}
}
