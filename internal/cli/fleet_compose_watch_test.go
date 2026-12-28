package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/sortie/internal/vm"
)

func TestComposeInitCreatesManifestExclusively(t *testing.T) {
	a := &App{Out: new(bytes.Buffer), Err: new(bytes.Buffer)}
	file := filepath.Join(t.TempDir(), "sortie.yaml")
	args := []string{"compose", "--file", file, "init", "--non-interactive", "--service", "build", "--backend", "ssh"}
	if err := a.dispatch(t.Context(), args); err == nil {
		t.Fatal("init accepted SSH without a host")
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("invalid init left a manifest: %v", err)
	}
	args = append(args, "--host", "builder.example")
	if err := a.dispatch(t.Context(), args); err != nil {
		t.Fatal(err)
	}
	cfg, err := readCompose(file)
	svc := cfg.Services["build"]
	if err != nil || svc.Profile != "shell" || svc.Backend != "ssh" || svc.Host != "builder.example" {
		t.Fatalf("manifest = %+v, %v", svc, err)
	}
	if err := a.dispatch(t.Context(), args); err == nil {
		t.Fatal("init accepted an existing manifest")
	}
	got, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(got, cfg.source) {
		t.Fatalf("existing manifest changed: %q, %v", got, err)
	}
}

func TestComposeInitPrompts(t *testing.T) {
	name, profile, backend, host := "worker", "shell", "grok", ""
	out := new(bytes.Buffer)
	in := strings.NewReader("\nbench\nssh\n builder.example \n")
	if err := promptComposeInit(in, out, &name, &profile, &backend, &host); err != nil {
		t.Fatal(err)
	}
	if name != "worker" || profile != "bench" || backend != "ssh" || host != "builder.example" || !strings.Contains(out.String(), "SSH host") {
		t.Fatalf("answers = %q %q %q %q, prompts = %q", name, profile, backend, host, out)
	}
	if err := promptComposeInit(strings.NewReader(""), out, &name, &profile, &backend, &host); err == nil {
		t.Fatal("prompt accepted incomplete input")
	}
}

func TestComposeWatchIncremental(t *testing.T) {
	requireSyncTools(t)
	f := newFixture(t)
	a, s := f.app, f.s
	out := &bytes.Buffer{}
	a.Out = out
	dir := t.TempDir()
	file := filepath.Join(dir, "sortie.yaml")
	if err := os.WriteFile(file, []byte("services:\n  worker:\n    profile: shell\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := readCompose(file)
	if err != nil {
		t.Fatal(err)
	}
	s.Name = "current-worker"
	s.Labels = []string{cfg.project, "compose-slot=worker"}
	if err := a.Store.Save(s); err != nil {
		t.Fatal(err)
	}
	local := t.TempDir()
	changed := filepath.Join(local, "changed")
	removed := filepath.Join(local, "removed")
	for _, p := range []string{changed, removed} {
		if err := os.WriteFile(p, []byte("initial"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	passes := 0
	a.Sleep = func(ctx context.Context, d time.Duration) error {
		passes++
		if d != time.Second {
			t.Fatalf("watch interval = %s", d)
		}
		switch passes {
		case 1:
			if err := os.WriteFile(changed, []byte("updated"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(removed); err != nil {
				t.Fatal(err)
			}
		case 3:
			cancel()
		}
		return ctx.Err()
	}
	args := []string{"--interval", "1s", "worker", local, "~/watched"}
	before := f.srv.Conns()
	if err := a.composeWatch(ctx, append([]string{"--file", file}, args...)); !errors.Is(err, context.Canceled) {
		t.Fatalf("watch = %v, output = %q", err, out)
	}
	if conns := f.srv.Conns() - before; conns != 1 {
		t.Errorf("watch used %d connections across 3 passes, want 1", conns)
	}
	if passes != 3 || strings.Count(out.String(), "uploaded") != 2 ||
		!strings.Contains(out.String(), "uploaded 2 files") || !strings.Contains(out.String(), "uploaded 1 file\n") {
		t.Fatalf("watch after %d passes = %q", passes, out)
	}
	v, err := vm.Dial(t.Context(), connOf(s))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	got, err := v.OutputCtx(t.Context(), `test -f "$HOME/watched/removed" && cat "$HOME/watched/changed"`)
	if err != nil || got != "updated" {
		t.Fatalf("remote state = %q, %v", got, err)
	}
	out.Reset()
	a.Sleep = nil
	if err := a.dispatch(t.Context(), []string{"-o", "json", "compose", "--file", file, "watch", "--once", "worker", local, "~/watched"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"output":"uploaded 0 files"`) {
		t.Fatalf("single pass JSON = %s", out)
	}
}
