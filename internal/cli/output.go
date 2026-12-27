package cli

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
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
	{Kind: kindInterrupted, ExitCode: 130, Description: "Ctrl-C, SIGTERM or a closed terminal"},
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
	kind := kindInternal
	if _, ok := errors.AsType[usageError](err); ok {
		kind = kindUsage
	} else if errors.Is(err, context.Canceled) {
		kind = kindInterrupted
	} else if kerr, ok := errors.AsType[kindError](err); ok {
		kind = kerr.kind
	} else if _, ok := errors.AsType[session.NotFoundError](err); ok {
		kind = kindNotFound
	}
	for _, k := range errorKinds {
		if k.Kind == kind {
			return kind, k.ExitCode
		}
	}
	return kindInternal, 1
}

// attachedOutput reports a format attached to -o, as in -ojson.
func attachedOutput(arg string) bool {
	return slices.Contains([]string{"-o" + outputAuto, "-o" + outputText, "-o" + outputJSON}, arg)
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
		case attachedOutput(arg):
			val, args = arg[2:], args[1:]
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

// optionTakesValue reports whether arg, an option of cmd without "=", takes the next argument as its value.
func optionTakesValue(cmd, arg string) bool {
	i := schemaIndex(cmd)
	if i < 0 {
		return false
	}
	find := func(name string) int {
		return slices.IndexFunc(schemaCommands[i].Args, func(o schemaArg) bool { return o.Name == name || o.Short == name })
	}
	valued := func(j int) bool { return schemaCommands[i].Args[j].Type != "boolean" }
	if j := find(arg); j >= 0 {
		return valued(j)
	}
	if strings.HasPrefix(arg, "--") {
		return false
	}
	if j := find("-" + arg); j >= 0 { // -label
		return valued(j)
	}
	for k, c := range arg[1:] { // -dp: the last letter may take a value
		j := find("-" + string(c))
		if j < 0 {
			return false
		}
		if valued(j) {
			return arg[1+k:] == string(c)
		}
	}
	return false
}

// optionsOf returns the options cmd reads from args, without the values that follow them. It stops at
// "--", for ssh, exec and run at the first operand, and for batch at exec: the rest is a remote command,
// or the profile and its arguments.
func optionsOf(cmd string, args []string) []string {
	var options []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			return options
		case isFlagArg(arg):
			options = append(options, arg)
			if !strings.Contains(arg, "=") && optionTakesValue(cmd, arg) {
				i++
			}
		case cmd == "ssh" || cmd == "exec" || cmd == "run" || cmd == "batch" && arg == "exec":
			return options
		}
	}
	return options
}

// misplacedGlobalOutput reports an -o/--output token cmd would reject as an unknown flag,
// returning only the option name (never a value after "=").
func misplacedGlobalOutput(cmd string, args []string) (string, bool) {
	for _, arg := range optionsOf(cmd, args) {
		if name, _, _ := strings.Cut(arg, "="); name == "-o" || name == "--output" || attachedOutput(name) {
			return name, true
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

func optionalInt(n int) *int {
	if n == 0 {
		return nil
	}
	return &n
}

func optionalFloat(v float64) *float64 {
	if v == 0 {
		return nil
	}
	return &v
}

// templateData is the struct v for a Go template: its fields by name, with pointers followed and an absent
// value empty. A template prints a nil pointer as <nil>, and eq refuses any pointer.
func templateData(v reflect.Value) any {
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return ""
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return v.Interface()
	}
	fields := map[string]any{}
	for field, value := range v.Fields() {
		fields[field.Name] = templateData(value)
	}
	return fields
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
	GPU               *string  `json:"gpu"`
	GPUCount          *int     `json:"gpu_count"`
	CostPerHour       *float64 `json:"cost_per_hour"`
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
