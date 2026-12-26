package cli

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/session"
	"golang.org/x/term"
	"gopkg.in/yaml.v3"
)

func (a *App) composeInit(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("compose init", flag.ContinueOnError)
	file := fs.String("file", "sortie.yaml", "`path` of the new manifest")
	fs.StringVar(file, "f", "sortie.yaml", "short for --file")
	noninteractive := fs.Bool("non-interactive", false, "use flag values and defaults without prompting")
	name := fs.String("service", "worker", "service `name`")
	profile := fs.String("profile", remote.ProfileShell, "profile `name` or script path")
	backend := fs.String("backend", defaultBackend, "backend `name`")
	host := fs.String("host", "", "server `[USER@]HOST[:PORT]` for the ssh backend")
	a.setUsage(fs, "sortie compose init [OPTIONS]", "Create a single-service manifest. An existing file is preserved.\n\nExample: sortie compose init --backend ssh --host user@worker")
	help, err := a.parseNoArgs(fs, args, "compose init takes no positional arguments; name the manifest with --file")
	if help || err != nil {
		return err
	}
	if *file == "" {
		return usageErrf("--file needs a value")
	}
	*name = strings.TrimSpace(*name)
	*profile = strings.TrimSpace(*profile)
	*backend = foldBackendName(strings.TrimSpace(*backend))
	*host = strings.TrimSpace(*host)
	if !session.ValidName(*name) {
		return usageErrf("invalid --service (%s)", nameRules)
	}
	if *profile == "" {
		return usageErrf("--profile needs a value")
	}
	if *backend == "" {
		return usageErrf("--backend needs a value")
	}
	if *noninteractive && *backend == "ssh" && *host == "" {
		return usageErrf("--backend=ssh needs --host")
	}
	if info, err := os.Lstat(*file); err == nil {
		if info.IsDir() {
			return fmt.Errorf("Compose manifest path is a directory")
		}
		return fmt.Errorf("Compose manifest already exists")
	} else if !os.IsNotExist(err) {
		return err
	}
	if !*noninteractive && !a.json && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd())) {
		answered := make(chan error, 1)
		go func() { answered <- promptComposeInit(os.Stdin, a.errWriter(), name, profile, backend, host) }()
		select {
		case err := <-answered:
			if err != nil {
				return err
			}
		case <-ctx.Done(): // Ctrl-C does not end the read
			return ctx.Err()
		}
		*name = strings.TrimSpace(*name)
		*profile = strings.TrimSpace(*profile)
		*backend = foldBackendName(strings.TrimSpace(*backend))
		*host = strings.TrimSpace(*host)
	}
	switch {
	case !session.ValidName(*name):
		return usageErrf("invalid --service (%s)", nameRules)
	case *profile == "":
		return usageErrf("--profile needs a value")
	case *backend == "":
		return usageErrf("--backend needs a value")
	case *backend == "ssh" && *host == "":
		return usageErrf("--backend=ssh needs --host")
	}
	shown := ""
	if strings.ContainsAny(*profile, "/"+string(os.PathSeparator)) {
		shown = scriptName(*profile, *name)
	}
	cfg := composeSpec{Services: map[string]service{
		*name: {Profile: *profile, Backend: *backend, Host: *host, ServiceExtras: ServiceExtras{ProfileName: shown}},
	}, project: "compose=init"}
	if _, err := cfg.jobs(newFleetState()); err != nil {
		return err
	}
	type initService struct {
		Profile     string
		ProfileName string `yaml:"profile_name,omitempty"`
		Backend     string
		Host        string `yaml:"host,omitempty"`
	}
	b, err := yaml.Marshal(struct{ Services map[string]initService }{
		Services: map[string]initService{*name: {*profile, shown, *backend, *host}},
	})
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := publishFleetFile(*file, b, true); err != nil {
		if os.IsExist(err) {
			return fmt.Errorf("Compose manifest already exists")
		}
		return err
	}
	return a.fleetResults(ctx, []outcome{{Target: *file, Output: "created manifest"}}, false, "")
}

func promptComposeInit(in io.Reader, out io.Writer, name, profile, backend, host *string) error {
	scanner := bufio.NewScanner(in)
	for _, field := range []struct {
		label string
		value *string
	}{{"Service", name}, {"Profile", profile}, {"Backend", backend}, {"SSH host", host}} {
		if field.value == host && foldBackendName(strings.TrimSpace(*backend)) != "ssh" {
			break
		}
		prompt := field.label + ": "
		if *field.value != "" {
			prompt = fmt.Sprintf("%s [%s]: ", field.label, *field.value)
		}
		if _, err := io.WriteString(out, prompt); err != nil {
			return err
		}
		if !scanner.Scan() {
			if err := scanner.Err(); err != nil {
				return err
			}
			return usageErrf("Compose init input ended before all answers were supplied")
		}
		if answer := strings.TrimSpace(scanner.Text()); answer != "" {
			*field.value = answer
		}
	}
	return nil
}

// scriptName suggests a profile_name for a script: its file name, or else the service's name.
func scriptName(path, service string) string {
	base := filepath.Base(path)
	for _, name := range []string{strings.TrimSuffix(base, filepath.Ext(base)), service} {
		if session.ValidName(name) && !remote.KnownProfile(name) {
			return name
		}
	}
	return "script"
}
