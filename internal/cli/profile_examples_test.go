package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/sortie/internal/session"
)

func TestProfileExamples(t *testing.T) {
	examples, err := filepath.Abs("../../examples")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	workdir := filepath.Join(root, "work")
	envDir := filepath.Join(root, "sortie-example-env")
	for _, dir := range []string{workdir, envDir} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(workdir)
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("SSH_AUTH_SOCK", "")
	t.Setenv("SORTIE_SSH_KEY", "")
	for name, value := range map[string]string{
		"code-server": "PASSWORD=test-fixture",
		"jupyter":     "JUPYTER_TOKEN=test-fixture",
		"postgres":    "POSTGRES_PASSWORD=test-fixture",
		"vllm":        "VLLM_MODEL=/srv/models/test",
	} {
		if err := os.WriteFile(filepath.Join(envDir, name+".env"), []byte(value+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var out bytes.Buffer
	app := &App{Out: &out, Err: &out, Store: session.Store{Dir: t.TempDir()}}
	ctx := context.Background()
	for _, name := range []string{
		"buildkit", "code-server", "devcontainer", "docker", "gust", "jupyter", "ollama",
		"paseo", "playwright", "postgres", "ray", "redis", "vllm",
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(examples, name+".yaml")
			cfg, err := readCompose(file)
			if err != nil {
				t.Fatal(err)
			}
			s, ok := cfg.Services[name]
			if !ok || len(cfg.Services) != 1 || s.Backend != "ssh" ||
				s.Host != "worker.example.invalid" || s.Profile != name ||
				s.replicas() > 1 || s.Reconcile || len(s.Setup) != 0 {
				t.Fatalf("expected one explicit SSH workload for %s: %+v", name, cfg.Services)
			}
			out.Reset()
			if err := app.dispatch(ctx, []string{"help", "profile", name}); err != nil ||
				!strings.Contains(out.String(), "docs/profiles/"+name+".md") {
				t.Fatalf("profile help: %v\n%s", err, &out)
			}
			out.Reset()
			if err := app.dispatch(ctx, []string{"compose", "--file", file, "config"}); err != nil ||
				!strings.Contains(out.String(), name) {
				t.Fatalf("manifest preview: %v\n%s", err, &out)
			}
		})
	}
}
