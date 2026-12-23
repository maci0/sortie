package cli

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
	"gopkg.in/yaml.v3"
)

func (a *App) composeInit(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("compose init", flag.ContinueOnError)
	file := fs.String("file", "sortie.yaml", "path of the new manifest")
	fs.StringVar(file, "f", "sortie.yaml", "short for --file")
	noninteractive := fs.Bool("non-interactive", false, "use flag values and defaults without prompting")
	name := fs.String("service", "worker", "service name")
	profile := fs.String("profile", "shell", "profile name or script path")
	backend := fs.String("backend", "grok", "backend name")
	host := fs.String("host", "", "SSH host for the ssh backend")
	a.setUsage(fs, "sortie compose init [OPTIONS]", "Create a single-service manifest. An existing file is preserved.\n\nExample: sortie compose init --backend ssh --host user@worker")
	extra, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return err
	}
	if len(extra) != 0 {
		return usageErrf("compose init takes no positional arguments; name the manifest with --file")
	}
	if _, err := os.Lstat(*file); err == nil {
		return usageErrf("Compose manifest already exists")
	} else if !os.IsNotExist(err) {
		return err
	}
	if !*noninteractive && !a.json && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd())) {
		if err := promptComposeInit(os.Stdin, a.Err, name, profile, backend, host); err != nil {
			return err
		}
	}
	if *name == "" || *profile == "" || *backend == "" || (*backend == "ssh" && *host == "") {
		return usageErrf("set a service, profile and backend, and provide --host for SSH")
	}
	cfg := composeSpec{Services: map[string]service{
		*name: {Profile: *profile, Backend: *backend, Host: *host},
	}, project: "compose=init"}
	if _, err := cfg.jobs(newFleetState()); err != nil {
		return err
	}
	type initService struct {
		Profile string
		Backend string
		Host    string `yaml:"host,omitempty"`
	}
	b, err := yaml.Marshal(struct{ Services map[string]initService }{
		Services: map[string]initService{*name: {*profile, *backend, *host}},
	})
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := publishFleetFile(*file, b, true); err != nil {
		if os.IsExist(err) {
			return usageErrf("Compose manifest already exists")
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
		if field.value == host && *backend != "ssh" {
			break
		}
		if _, err := fmt.Fprintf(out, "%s [%s]: ", field.label, *field.value); err != nil {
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
