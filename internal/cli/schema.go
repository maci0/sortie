package cli

import (
	"slices"
	"strings"
)

// clispecVersion names the clispec.dev version emitted by the schema command.
const clispecVersion = "0.3"

// schemaDoc is the capability document `sortie schema` prints (https://clispec.dev/schema/v0.3.json).
type schemaDoc struct {
	Clispec     string          `json:"clispec"`
	Name        string          `json:"name"`
	Version     string          `json:"version"`
	Description string          `json:"description"`
	Output      schemaOutput    `json:"output"`
	GlobalArgs  []schemaArg     `json:"global_args"`
	Errors      []schemaError   `json:"errors"`
	Outcomes    []schemaOutcome `json:"outcomes"`
	Commands    []schemaCommand `json:"commands"`
	Extensions  map[string]any  `json:"extensions"`
}

type schemaOutput struct {
	TTY   string `json:"tty"`
	Piped string `json:"piped"`
}

type schemaArg struct {
	Name        string   `json:"name"`
	Short       string   `json:"short,omitempty"`
	Type        string   `json:"type"`
	Default     any      `json:"default,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	Required    bool     `json:"required,omitempty"` // refused as a usage error when absent, whatever the action
	Description string   `json:"description"`
}

type schemaError struct {
	Kind        string `json:"kind"`
	ExitCode    int    `json:"exit_code"`
	Description string `json:"description"`
}

type schemaOutcome struct {
	Code        int    `json:"code"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type schemaField struct {
	Name     string        `json:"name"`
	Type     string        `json:"type"`
	Nullable bool          `json:"nullable,omitempty"`
	Items    *schemaItems  `json:"items,omitempty"`
	Fields   []schemaField `json:"fields,omitempty"`
}

type schemaItems struct {
	Type   string        `json:"type"`
	Fields []schemaField `json:"fields,omitempty"`
}

type schemaCommand struct {
	Name         string         `json:"name"`
	Description  string         `json:"description"`
	Effects      string         `json:"effects"`
	OutputKind   string         `json:"output_kind"`
	Cardinality  string         `json:"cardinality,omitempty"`
	MediaType    string         `json:"media_type,omitempty"`
	RequiresTTY  bool           `json:"requires_tty,omitempty"`
	Args         []schemaArg    `json:"args,omitempty"`
	OutputFields []schemaField  `json:"output_fields,omitempty"`
	Errors       []string       `json:"errors,omitempty"`
	Outcomes     []string       `json:"outcomes,omitempty"`
	Extensions   map[string]any `json:"extensions,omitempty"`
}

// Field shorthands for the command table.
func str(name string) schemaField     { return schemaField{Name: name, Type: "string"} }
func optStr(name string) schemaField  { return schemaField{Name: name, Type: "string", Nullable: true} }
func boolean(name string) schemaField { return schemaField{Name: name, Type: "boolean"} }
func integer(name string) schemaField { return schemaField{Name: name, Type: "integer"} }

// idArg is the optional session ID most commands take.
var idArg = schemaArg{Name: "ID", Type: "string", Description: "session ID or name; defaults to the newest session for this repo, or the only session"}

// firstWordIDArg is the session ID of ssh and exec.
var firstWordIDArg = schemaArg{Name: "ID", Type: "string", Description: "session ID or name; defaults to the newest session for this repo, or the only session; without an ID, put -- before COMMAND"}

// requiredIDArg is the session ID of commands that never pick a default.
var requiredIDArg = schemaArg{Name: "ID", Type: "string", Required: true, Description: "session ID or name"}

// idsArg is idArg for commands that accept several.
var idsArg = schemaArg{Name: "ID", Type: "string[]", Description: "session IDs or names; without one, the newest session for this repo, or the only session"}

// baseErrors are the kinds Main reports for every command: a bad flag or argument, a failed stdout
// write, an interrupt, and any other failure.
var baseErrors = []string{kindUsage, kindIO, kindInterrupted, kindInternal}

// errorsOf is baseErrors plus a command's own kinds.
func errorsOf(extra ...string) []string { return append(slices.Clone(baseErrors), extra...) }

// sessionErrors is errorsOf plus the session-lookup failure most session commands report.
var sessionErrors = errorsOf(kindNotFound)

// schemaCommands is every command sortie dispatches, as the schema document describes it.
var schemaCommands = []schemaCommand{
	{
		Name: "run", Description: "Start a machine, run a launch profile on it, and attach; with --detach, print the session and return.",
		Effects: "non_idempotent", OutputKind: "data", Cardinality: "single",
		Args: []schemaArg{
			{Name: "--workdir", Short: "-w", Type: "path", Description: "absolute script directory"}, {Name: "--pull", Type: "string", Enum: []string{"always", "missing", "never"}, Description: "image pull policy"}, {Name: "--publish", Short: "-p", Type: "string", Description: "LOCAL:REMOTE loopback TCP ports"}, {Name: "--connect-attempts", Type: "integer", Default: 5, Description: "initial SSH attempts, 1-20"}, {Name: "--restart", Type: "string", Enum: []string{"no", "on-failure"}, Default: "no", Description: "restart a failed detached script"}, {Name: "--supervise", Type: "boolean", Description: "monitor a detached workload on Unix"}, {Name: "--ttl", Type: "duration", Description: "lifetime from launch, request safe removal on expiry"}, {Name: "--upload", Type: "string[]", Description: "local:remote input paths"}, {Name: "--setup", Type: "string[]", Description: "local Bash scripts run in order on the machine before the profile"}, {Name: "--download", Type: "string[]", Description: "remote:local output paths"}, {Name: "--rm", Type: "boolean", Description: "remove after foreground completion and successful transfers"}, {Name: "--timeout", Type: "duration", Description: "stop the workload after this runtime"}, {Name: "--replicas", Type: "integer", Description: "number of detached runs, up to 256"}, parallelArg, dryArg,
			{Name: "--name", Type: "string", Description: "unique session name"}, {Name: "--label", Short: "-l", Type: "string[]", Description: "KEY=VALUE metadata, repeatable"},
			{Name: "--backend", Type: "string", Enum: []string{"agy", "grok", "provider", "ssh"}, Description: "backend (default: $SORTIE_BACKEND, else grok)"},
			{Name: "--host", Type: "string", Description: "[USER@]HOST[:PORT] for the ssh backend"},
			{Name: "--provider", Type: "string", Description: "external provider name for the provider backend (runs sortie-provider-<NAME>)"},
			{Name: "--provider-opt", Type: "string[]", Description: "KEY=VALUE option passed to the external provider (repeatable)"},
			{Name: "--env-file", Type: "path", Description: "NAME=VALUE lines exported to gauntlet or a script profile, uploaded over SSH; required keys are checked before the machine starts"},
			{Name: "--env", Short: "-e", Type: "string[]", Description: "NAME whose value, from sortie's environment, joins the env file (repeatable; wins over --env-file); NAME=VALUE is a usage error"},
			{Name: "--image", Type: "string", Description: "container image to run the script profile in"},
			{Name: "--detach", Short: "-d", Type: "boolean", Description: "start the run but do not attach"},
			{Name: "--interactive", Short: "-i", Type: "boolean", Description: "accepted for docker run compatibility"},
			{Name: "--tty", Short: "-t", Type: "boolean", Description: "accepted for docker run compatibility"},
			{Name: "--keep", Type: "boolean", Description: "keep a cloud VM after the profile exits"},
			{Name: "--message", Type: "string", Description: "extra instructions for a cloud agent (no secrets)"},
			{Name: "--rendezvous", Type: "string", Enum: []string{"ntfy", "gitref", "tailnet", "boot"}, Description: "how a cloud VM reports its address (default ntfy; gitref needs a private repo; tailnet needs TS_AUTHKEY on the VM and this host on the tailnet; boot starts SSH from the Grok environment)"},
			{Name: "PROFILE", Type: "string", Required: true, Description: "after the flags: a launch profile (" + strings.Join(launchProfiles(), ", ") + "), or a path containing / to your own #! script"},
			{Name: "ARGS", Type: "string[]", Description: "after PROFILE, verbatim: arguments for the profile"},
		},
		OutputFields: []schemaField{str("id"), str("backend"), str("profile")},
		Errors:       errorsOf(kindTTYRequired),
		Extensions: map[string]any{
			"x-idempotency":     "each run starts a new machine; no request key exists because the provider APIs take none",
			"x-replicas-output": fleetFields,
			"x-dry-run-output":  fleetFields,
			"x-managed-output":  []schemaField{str("id"), str("backend"), str("profile"), integer("exit_code")},
			"x-attached":        "without --detach, run needs a terminal and attaches it instead of printing JSON",
		},
	},
	{
		Name: "attach", Description: "Reattach the terminal to the run (detach: Ctrl-b d).",
		Effects: "read_only", OutputKind: "opaque", MediaType: "application/octet-stream", RequiresTTY: true,
		Args: []schemaArg{idArg}, Errors: errorsOf(kindTTYRequired, kindNotFound),
	},
	{
		Name: "logs", Description: "Show or follow the run log.",
		Effects: "read_only", OutputKind: "opaque", MediaType: "text/plain",
		Args: []schemaArg{idArg, {Name: "--saved", Type: "boolean", Description: "read the saved local log by ID or name; after removal, only by numeric ID"}, {Name: "--follow", Short: "-f", Type: "boolean", Default: "true", Description: "follow new lines, use --follow=false for a snapshot"}, {Name: "--tail", Short: "-n", Type: "string", Default: "all", Description: "all or a nonnegative line count"}}, Errors: sessionErrors,
	},
	{
		Name: "ssh", Description: "Open a shell on the machine, or run one command and exit with its status.",
		Effects: "non_idempotent", OutputKind: "opaque", MediaType: "application/octet-stream",
		Args:       []schemaArg{firstWordIDArg, {Name: "COMMAND", Type: "string[]", Description: "command to run; without it, a shell that needs a terminal"}},
		Errors:     errorsOf(kindTTYRequired, kindNotFound),
		Extensions: map[string]any{"x-idempotency": "runs an arbitrary command", "x-remote-exit-status": true},
	},
	{
		Name: "exec", Description: "Run one command on the machine and exit with its status.",
		Effects: "non_idempotent", OutputKind: "opaque", MediaType: "application/octet-stream",
		Args:       []schemaArg{{Name: "--interactive", Short: "-i", Type: "boolean", Description: "accepted for docker exec compatibility; stdin is always forwarded"}, {Name: "--tty", Short: "-t", Type: "boolean", Description: "fail without a terminal"}, firstWordIDArg, {Name: "COMMAND", Type: "string[]", Required: true, Description: "command to run"}},
		Errors:     errorsOf(kindTTYRequired, kindNotFound),
		Extensions: map[string]any{"x-idempotency": "runs an arbitrary command", "x-remote-exit-status": true},
	},
	{
		Name: "status", Description: "Machine state and whether the profile still runs; asks a finished Grok agent to resume.",

		Effects: "idempotent", OutputKind: "data", Cardinality: "single",
		Args: []schemaArg{idArg},
		OutputFields: []schemaField{optStr("name"), {Name: "labels", Type: "array", Items: &schemaItems{Type: "string"}}, str("id"), str("backend"), optStr("repo"), optStr("branch"), str("profile"),
			str("machine"), optStr("machine_error"), str("run"), boolean("resumed")},
		Errors: sessionErrors,
	},
	{
		Name: "wait", Description: "Block until the profile exits, then exit with its status.",
		Effects: "read_only", OutputKind: "data", Cardinality: "single",
		Args:         []schemaArg{idArg, {Name: "--timeout", Type: "duration", Description: "give up waiting with exit status 124, without stopping the workload"}, {Name: "--interval", Type: "duration", Default: "1m0s", Description: "poll period"}},
		OutputFields: []schemaField{str("id"), integer("exit_code")},
		Errors:       errorsOf(kindNotFound, kindTimeout),
		Extensions:   map[string]any{"x-remote-exit-status": true},
	},
	{
		Name: "pull", Description: "Fetch a gauntlet run's commits and uncommitted work into refs/remotes/sortie-ID.",
		Effects: "idempotent", OutputKind: "data", Cardinality: "single",
		Args: []schemaArg{idArg},
		OutputFields: []schemaField{str("id"), {Name: "refs", Type: "array", Items: &schemaItems{Type: "object",
			Fields: []schemaField{str("ref"), str("subject")}}}},
		Errors: sessionErrors,
	},
	{
		Name:        "ls",
		Args:        []schemaArg{{Name: "--all", Short: "-a", Type: "boolean", Description: "include all sessions (default)"}, {Name: "--watch", Type: "boolean", Description: "refresh every 5 seconds"}, {Name: "--sort", Type: "string", Enum: []string{"created", "name", "backend", "profile"}, Description: "sort order"}, {Name: "--quiet", Short: "-q", Type: "boolean", Description: "IDs only, text mode"}, {Name: "--format", Type: "string", Description: "print each session through a Go template, text mode"}, {Name: "--filter", Short: "-f", Type: "string[]", Description: "match backend, profile, name, label or status"}},
		Description: "List sessions with machine state and installed versions.",
		Extensions:  map[string]any{"x-aliases": []string{"list", "ps"}, "x-watch-format": "ndjson"},
		Effects:     "idempotent", OutputKind: "data", Cardinality: "bounded",
		OutputFields: []schemaField{{Name: "items", Type: "array", Items: &schemaItems{Type: "object", Fields: []schemaField{
			optStr("name"), {Name: "labels", Type: "array", Items: &schemaItems{Type: "string"}}, str("id"), str("backend"), str("machine"), optStr("repo"), optStr("branch"), str("profile"), str("created"),
			boolean("deploy_key"), optStr("sortie_version"), optStr("gauntlet_version"), optStr("microagent_version"),
			str("dir"), optStr("host"),
		}}}},
		Errors: errorsOf(),
	},
	{
		Name: "rm", Description: "Stop the run, release the machine, permanently delete its Grok conversation, and remove the session and deploy key.",
		Effects: "non_idempotent", OutputKind: "data", Cardinality: "single",
		Args: []schemaArg{{Name: "ID", Type: "string[]", Description: "session IDs or names, or Grok agent IDs (bc-...) no session tracks, which need --force; without one, the newest session for this repo, or the only session"},
			{Name: "--dry-run", Type: "boolean", Description: "preview targets"}, {Name: "--all", Type: "boolean", Description: "remove every session"},
			{Name: "--force", Short: "-f", Type: "boolean", Description: "remove despite unpushed work, a cloud shell session, or no connection"}},
		OutputFields: []schemaField{{Name: "removed", Type: "array", Items: &schemaItems{Type: "string"}}},
		Errors:       sessionErrors,
		Extensions:   map[string]any{"x-dry-run-output": []schemaField{stringsField("targets"), boolean("dry_run")}, "x-idempotency": "a removed session ID no longer resolves, so a repeat reports not_found"},
	},
	{
		Name: "prune", Args: []schemaArg{dryArg}, Extensions: map[string]any{"x-dry-run-output": []schemaField{stringsField("targets"), boolean("dry_run")}}, Description: "Forget archived or cancelled Grok sessions, preserving saved logs.",
		Effects: "idempotent", OutputKind: "data", Cardinality: "single",
		OutputFields: []schemaField{{Name: "removed", Type: "array", Items: &schemaItems{Type: "string"}}},
		Errors:       errorsOf(),
	},
	{
		Name: "doctor", Description: "Check local prerequisites for a backend and profile without starting anything.",
		Effects: "read_only", OutputKind: "data", Cardinality: "single",
		Args: []schemaArg{
			{Name: "--backend", Type: "string", Enum: []string{"agy", "grok", "provider", "ssh"}, Description: "backend to check"},
			{Name: "--host", Type: "string", Description: "[USER@]HOST[:PORT] for the ssh backend"},
			{Name: "--provider", Type: "string", Description: "external provider name for the provider backend"},
			{Name: "--profile", Type: "string", Default: "gauntlet", Enum: launchProfiles(), Description: "launch profile to check for"},
			{Name: "--all", Type: "boolean", Description: "also check other backends, rendezvous, workers and local services"}},
		OutputFields: []schemaField{str("backend"), boolean("ok"), {Name: "checks", Type: "array", Items: &schemaItems{Type: "object",
			Fields: []schemaField{str("name"), str("status"), optStr("message")}}}},
		Errors: errorsOf(kindCheckFailed),
	},
	{
		Name: "update", Description: "Replace this binary with the latest checksum-verified release, keeping the old one as .prev.",
		Effects: "idempotent", OutputKind: "data", Cardinality: "single",
		Args: []schemaArg{{Name: "--check", Short: "-c", Type: "boolean", Description: "only report whether a newer release exists"}},
		OutputFields: []schemaField{str("current"), str("latest"), boolean("update_available"), boolean("changed"),
			optStr("previous")},
		Errors:   errorsOf(),
		Outcomes: []string{"update_available"},
	},
	{
		Name: "profiles", Description: "List built-in profiles and required or paired environment keys.",
		Effects: "read_only", OutputKind: "data", Cardinality: "bounded",
		OutputFields: []schemaField{{Name: "items", Type: "array", Items: &schemaItems{Type: "object", Fields: []schemaField{
			str("name"),
			{Name: "required", Type: "array", Items: &schemaItems{Type: "string"}},
			{Name: "paired", Type: "array", Items: &schemaItems{Type: "string"}},
		}}}},
		Errors: errorsOf(),
	},
	{
		Name: "version", Description: "Print the version.",
		Effects: "read_only", OutputKind: "data", Cardinality: "single",
		OutputFields: []schemaField{str("name"), str("version")},
		Errors:       errorsOf(),
	},
	{
		Name: "help", Description: "Show help for the whole CLI or one command.",
		Effects: "read_only", OutputKind: "opaque", MediaType: "text/plain",
		Args:   []schemaArg{{Name: "COMMAND", Type: "string", Description: "command or topic type (profile, backend, rendezvous)"}, {Name: "NAME", Type: "string", Description: "topic name"}},
		Errors: errorsOf(),
	},
	{
		Name: "schema", Description: "Print this capability document, or only the named command's entry.",
		Effects: "read_only", OutputKind: "data", Cardinality: "single",
		Args: []schemaArg{{Name: "COMMAND", Type: "string", Description: "command to narrow the document to"}},
		OutputFields: []schemaField{str("clispec"), str("name"), str("version"), str("description"),
			{Name: "output", Type: "object"}, {Name: "global_args", Type: "array", Items: &schemaItems{Type: "object"}}, {Name: "errors", Type: "array", Items: &schemaItems{Type: "object"}},
			{Name: "outcomes", Type: "array", Items: &schemaItems{Type: "object"}}, {Name: "commands", Type: "array", Items: &schemaItems{Type: "object"}}, {Name: "extensions", Type: "object"}},
		Errors: errorsOf(),
	},
}

// schema prints the capability document, narrowed to one command when args name it. It needs no
// network, credentials, or session store.
func (a *App) schema(args []string) error {
	if len(args) > 1 {
		return usageErrf("schema takes at most one command")
	}
	cmds := schemaCommands
	if len(args) > 0 {
		name := args[0]
		cmds = nil
		for _, c := range schemaCommands {
			aliases, _ := c.Extensions["x-aliases"].([]string)
			if c.Name == name || slices.Contains(aliases, name) {
				cmds = []schemaCommand{c}
			}
		}
		if cmds == nil {
			return usageErrf("schema: %s", unknownCommandMsg(name))
		}
	}
	return a.emit(schemaDoc{
		Clispec:     clispecVersion,
		Name:        "sortie",
		Version:     a.Version,
		Description: "Start a remote machine and run a launch profile on it over SSH.",
		Output:      schemaOutput{TTY: outputText, Piped: outputText},
		GlobalArgs: []schemaArg{{Name: "--output", Short: "-o", Type: "string", Default: outputAuto,
			Enum: []string{outputAuto, outputText, outputJSON}, Description: "output format, before the command; auto is text"}},
		Errors: errorKinds,
		Outcomes: []schemaOutcome{{Code: exitUpdateAvailable, Name: "update_available",
			Description: "update --check found a newer release"}},
		Commands: cmds,
		Extensions: map[string]any{
			"x-remote-exit-status": "wait and ssh exit with the remote command's status (0-255), which can equal any code above",
		},
	})
}
