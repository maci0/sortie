package cli

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/maci0/sortie/internal/session"
)

// Values of the global -o/--output flag (clispec.dev). auto is text both on a terminal and in a
// pipe: sortie keeps its text default and declares it in the schema document.
const (
	outputAuto = "auto"
	outputText = "text"
	outputJSON = "json"
)

// exitUpdateAvailable is the outcome code of `update --check` when a newer release exists. It
// differs from every error code, so a script can tell "update available" from a failed check.
const exitUpdateAvailable = 3

// Error kinds Main reports, with their exit codes in errorKinds.
const (
	kindUsage       = "usage"
	kindNotFound    = "not_found"
	kindTTYRequired = "tty_required"
	kindCheckFailed = "check_failed"
	kindIO          = "io"
	kindInterrupted = "interrupted"
	kindTimeout     = "timeout"
	kindInternal    = "internal"
)

// errorKinds is every error kind sortie reports, as the schema document declares them.
var errorKinds = []schemaError{
	{Kind: kindUsage, ExitCode: 2, Description: "a bad flag or argument, before anything ran"},
	{Kind: kindNotFound, ExitCode: 1, Description: "no session matches the ID, the repo, or the store"},
	{Kind: kindTTYRequired, ExitCode: 1, Description: "the command needs a terminal on stdin and stdout"},
	{Kind: kindCheckFailed, ExitCode: 1, Description: "a doctor check failed; stdout lists the checks"},
	{Kind: kindIO, ExitCode: 1, Description: "writing stdout failed"},
	{Kind: kindInterrupted, ExitCode: 130, Description: "Ctrl-C or SIGTERM"},
	{Kind: kindTimeout, ExitCode: 124, Description: "wait --timeout expired; the workload was not stopped"},
	{Kind: kindInternal, ExitCode: 1, Description: "any other failure; the message names it"},
}

// kindError tags an error with its error kind.
type kindError struct {
	kind string
	err  error
}

func (e kindError) Error() string { return e.err.Error() }
func (e kindError) Unwrap() error { return e.err }

func withKind(kind string, err error) error { return kindError{kind, err} }

// errorKindOf classifies an error Main reports and returns its kind and exit code.
func errorKindOf(err error) (string, int) {
	var kerr kindError
	var uerr usageError
	var nerr session.NotFoundError
	kind := kindInternal
	switch {
	case errors.As(err, &uerr):
		kind = kindUsage
	case errors.Is(err, context.Canceled):
		kind = kindInterrupted
	case errors.As(err, &kerr):
		kind = kerr.kind
	case errors.As(err, &nerr):
		kind = kindNotFound
	}
	for _, k := range errorKinds {
		if k.Kind == kind {
			return kind, k.ExitCode
		}
	}
	return kindInternal, 1
}

// parseGlobalFlags consumes the global flags in front of the command and returns the rest.
func (a *App) parseGlobalFlags(args []string) ([]string, error) {
	for len(args) > 0 {
		var val string
		switch arg := args[0]; {
		case arg == "-o" || arg == "--output":
			if len(args) < 2 {
				return nil, usageErrf("%s needs a value: auto, text or json", arg)
			}
			val, args = args[1], args[2:]
		case strings.HasPrefix(arg, "-o="), strings.HasPrefix(arg, "--output="):
			_, val, _ = strings.Cut(arg, "=")
			args = args[1:]
		default:
			return args, nil
		}
		switch val {
		case outputAuto, outputText:
			a.json = false
		case outputJSON:
			a.json = true
		default:
			return nil, usageErrf("--output must be auto, text or json")
		}
	}
	return args, nil
}

// misplacedGlobalOutput reports an -o/--output token cmd would reject as an unknown flag. It scans
// only where the command accepts flags: it stops at "--", and for ssh, exec and run at the first non-flag
// argument (the remote command, or the profile and its arguments, where the token is data).
func misplacedGlobalOutput(cmd string, args []string) (string, bool) {
	for _, arg := range args {
		if arg == "--" {
			return "", false
		}
		name, _, _ := strings.Cut(arg, "=")
		if name == "-o" || name == "--output" {
			return arg, true
		}
		if (cmd == "ssh" || cmd == "exec" || cmd == "run") && !isFlagArg(arg) {
			return "", false
		}
	}
	return "", false
}

// emit writes v to stdout as one line of JSON.
func (a *App) emit(v any) error { return json.NewEncoder(a.Out).Encode(v) }

// optional is s as a JSON value: null when empty.
func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// lsItem is one session in `ls -o json`.
type lsItem struct {
	Name              *string  `json:"name"`
	Labels            []string `json:"labels"`
	ID                string   `json:"id"`
	Backend           string   `json:"backend"`
	Machine           string   `json:"machine"`
	Repo              *string  `json:"repo"`
	Branch            *string  `json:"branch"`
	Profile           string   `json:"profile"`
	Created           string   `json:"created"`
	DeployKey         bool     `json:"deploy_key"`
	SortieVersion     *string  `json:"sortie_version"`
	GauntletVersion   *string  `json:"gauntlet_version"`
	MicroagentVersion *string  `json:"microagent_version"`
	Dir               string   `json:"dir"`  // local checkout pull writes into
	Host              *string  `json:"host"` // host:port over SSH; null for a tailcat relay
}

// pullResult is `pull -o json`: every ref under refs/remotes/sortie-ID after the fetch.
type pullResult struct {
	ID   string    `json:"id"`
	Refs []pullRef `json:"refs"`
}

type pullRef struct {
	Ref     string `json:"ref"`
	Subject string `json:"subject"`
}

// updateResult is `update -o json`: the running and latest versions, and what changed.
type updateResult struct {
	Current         string  `json:"current"`
	Latest          string  `json:"latest"`
	UpdateAvailable bool    `json:"update_available"`
	Changed         bool    `json:"changed"`
	Previous        *string `json:"previous"`
}

// sshHost is a session's host:port when sortie reaches it over SSH. A tailcat address is a
// relay credential, so it yields nil and never reaches JSON output.
func sshHost(s *session.Session) *string {
	if s.Transport != session.TransportSSH {
		return nil
	}
	return optional(s.Addr)
}
