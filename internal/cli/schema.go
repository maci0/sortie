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
	Value       string   `json:"-"` // placeholder in help, else one for Type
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
			{Name: "--workdir", Short: "-w", Type: "path", Description: "absolute working directory for a script or its container"},
			{Name: "--pull", Type: "string", Enum: []string{"always", "missing", "never"}, Description: "image pull policy, needs --image"},
			{Name: "--publish", Short: "-p", Type: "string[]", Description: "LOCAL:REMOTE loopback TCP ports to forward while waiting (repeatable, distinct local ports)"},
			{Name: "--connect-attempts", Type: "integer", Default: 5, Description: "initial SSH attempts, 1-20"},
			{Name: "--restart", Type: "string", Enum: []string{"no", "on-failure"}, Default: "no", Description: "restart a failed detached script"},
			{Name: "--supervise", Type: "boolean", Description: "monitor one detached workload locally (Unix)"},
			{Name: "--ttl", Type: "duration", Description: "deadline from launch, request safe removal on completion or expiry, also after an earlier --timeout"},
			{Name: "--upload", Type: "string[]", Description: "LOCAL:REMOTE file or directory to stage before launch (repeatable, new paths only)"},
			{Name: "--setup", Type: "string[]", Description: "local Bash script to run on the machine after uploads and before the profile (repeatable, in order; failure ends the launch)"},
			{Name: "--download", Type: "string[]", Description: "REMOTE:LOCAL results to copy after waiting (repeatable, in order, new paths only; keeps the VM)"},
			{Name: "--rm", Type: "boolean", Description: "wait and remove after completion and successful downloads"},
			{Name: "--timeout", Type: "duration", Description: "wait at most this long for the workload, then request a stop"},
			{Name: "--replicas", Type: "integer", Description: "number of sessions to launch, 1-256; more than one needs --detach"},
			{Name: "--parallel", Type: "integer", Default: 4, Description: "concurrent replica launches, 1-32, needs --replicas"},
			{Name: "--dry-run", Type: "boolean", Description: "preview the launch without contacting a provider"},
			{Name: "--name", Type: "string", Description: "unique session name (letter first, then letters, digits, ., _ or -)"},
			{Name: "--label", Short: "-l", Type: "string[]", Description: "searchable KEY=VALUE metadata (repeatable, no secrets)"},
			{Name: "--backend", Type: "string", Enum: []string{"agy", "grok", "provider", "runpod", "ssh"}, Description: "machine backend; agy is experimental and requires SORTIE_EXPERIMENTAL_AGY=1 (default: $SORTIE_BACKEND, else the config.yaml context, else grok)"},
			{Name: "--host", Type: "string", Description: "[USER@]HOST[:PORT] for the ssh backend (default: $SORTIE_HOST, else the config.yaml context); its host key must be in ~/.ssh/known_hosts"},
			{Name: "--provider", Type: "string", Description: "external provider name for the provider backend (default: $SORTIE_PROVIDER, else the config.yaml context); runs sortie-provider-<NAME> on PATH"},
			{Name: "--provider-opt", Type: "string[]", Description: "KEY=VALUE option passed to the external provider (repeatable, provider backend only)"},
			{Name: "--gpu", Type: "string", Description: "RunPod GPU type, short alias like RTX 4090, or auto for best value (default: $SORTIE_RUNPOD_GPU, else the config.yaml context, else auto)"},
			{Name: "--gpu-count", Type: "integer", Description: "GPUs per RunPod pod, 1-8 (default: $SORTIE_RUNPOD_GPU_COUNT, else the config.yaml context, else 1)"},
			{Name: "--runpod-cloud", Type: "string", Enum: []string{"secure", "community"}, Description: "RunPod cloud tier (default: $SORTIE_RUNPOD_CLOUD, else the config.yaml context, else secure)"},
			{Name: "--runpod-image", Type: "string", Description: "container image for the RunPod pod (default: $SORTIE_RUNPOD_IMAGE, else the config.yaml context, else RunPod PyTorch image)"},
			{Name: "--runpod-opt", Type: "string[]", Description: "KEY=VALUE option for the runpod backend (repeatable: disk, volume, datacenter, min-vram, min-vcpu, min-ram, max-price, workload, sort, cuda, template, network-volume)"},
			{Name: "--gauntlet-agent", Type: "string", Default: "microagent", Enum: []string{"microagent", "agy"}, Description: "Gauntlet worker CLI. agy requires terminal login and runs one quota-guarded Gemini Neon review loop"},
			{Name: "--env-file", Type: "path", Description: "NAME=VALUE lines exported to gauntlet or a script profile, uploaded over SSH; required keys are checked before the machine starts"},
			{Name: "--env", Short: "-e", Type: "string[]", Description: "NAME whose value, from sortie's environment, joins the env file (repeatable; wins over --env-file); NAME=VALUE is a usage error"},
			{Name: "--image", Type: "string", Description: "container image to run the script profile in (docker on the machine, privileged, host network)"},
			{Name: "--detach", Short: "-d", Type: "boolean", Description: "start the run, print its ID and do not attach"},
			{Name: "--interactive", Short: "-i", Type: "boolean", Description: "accepted for docker run compatibility; a foreground run attaches a terminal"},
			{Name: "--tty", Short: "-t", Type: "boolean", Description: "accepted for docker run compatibility; a foreground run attaches a terminal"},
			{Name: "--keep", Type: "boolean", Description: "keep a cloud VM alive after the profile exits; --timeout, --publish, --download and --restart=on-failure do the same, unless --ttl or --rm removes the session"},
			{Name: "--no-hold", Type: "boolean", Description: "Grok only: end the agent turn once SSH is up (zero hold tokens; default from $SORTIE_NO_HOLD or config.yaml no_hold; keep alive with sortie service, keepalive --no-turn or auto-wake on SSH dial)"},
			{Name: "--hold", Type: "boolean", Description: "Grok only: keep the agent hold turn even when $SORTIE_NO_HOLD or config.yaml sets no_hold (conflicts with --no-hold)"},
			{Name: "--message", Type: "string", Description: "extra instructions for a cloud agent (no secrets)"},
			{Name: "--rendezvous", Type: "string", Enum: []string{"tailcat", "ntfy", "gitref", "tailnet", "boot"}, Default: "boot", Description: "how a cloud VM reports its address (boot needs Grok and starts SSH from its environment; tailcat, the default on agy, goes straight to this host; ntfy depends on ntfy.sh, which limits and bans busy IP addresses; gitref needs a private repo; tailnet needs Grok, TS_AUTHKEY on the VM and this host on the tailnet)"},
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
		Args: []schemaArg{idArg, {Name: "--saved", Type: "boolean", Description: "read the saved local log by ID or name; after removal, only by numeric ID"}, {Name: "--follow", Short: "-f", Type: "boolean", Default: true, Description: "follow new lines, use --follow=false for a snapshot"}, {Name: "--tail", Short: "-n", Type: "string", Default: "all", Description: "all or a nonnegative line count"}}, Errors: sessionErrors,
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
		Args:       []schemaArg{{Name: "--interactive", Short: "-i", Type: "boolean", Description: "accepted for docker exec compatibility; stdin is always forwarded"}, {Name: "--tty", Short: "-t", Type: "boolean", Description: "fail without a terminal"}, {Name: "--git-login", Type: "boolean", Description: "first renew an expired GitHub login of a Grok VM, which can start an agent turn"}, firstWordIDArg, {Name: "COMMAND", Type: "string[]", Required: true, Description: "command to run"}},
		Errors:     errorsOf(kindTTYRequired, kindNotFound),
		Extensions: map[string]any{"x-idempotency": "runs an arbitrary command", "x-remote-exit-status": true},
	},
	{
		Name: "status", Description: "Machine state and whether the profile still runs; asks an idle Grok agent to resume.",

		Effects: "idempotent", OutputKind: "data", Cardinality: "single",
		Args: []schemaArg{idArg},
		OutputFields: []schemaField{optStr("name"), {Name: "labels", Type: "array", Items: &schemaItems{Type: "string"}}, str("id"), str("backend"), optStr("repo"), optStr("branch"), str("profile"),
			str("machine"), optStr("machine_error"), str("run"), boolean("resumed"),
			optStr("gpu"), {Name: "gpu_count", Type: "integer", Nullable: true}, {Name: "cost_per_hour", Type: "number", Nullable: true}},
		Errors: sessionErrors,
	},
	{
		Name: "wait", Description: "Block until the profile exits, then exit with its status.",
		Effects: "read_only", OutputKind: "data", Cardinality: "single",
		Args:         []schemaArg{idArg, {Name: "--timeout", Type: "duration", Description: "give up waiting with exit status 124, without stopping the workload"}, {Name: "--interval", Type: "duration", Default: "1m", Description: "poll period"}},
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
		Args:        []schemaArg{{Name: "--all", Short: "-a", Type: "boolean", Default: true, Description: "include all sessions; false for running only"}, {Name: "--watch", Type: "boolean", Description: "refresh every 5 seconds and when a Grok agent changes"}, {Name: "--sort", Type: "string", Default: "created", Enum: listSortKeys, Description: "sort order"}, {Name: "--quiet", Short: "-q", Type: "boolean", Description: "IDs only, text mode"}, {Name: "--format", Type: "string", Description: formatHelp}, {Name: "--filter", Short: "-f", Type: "string[]", Description: "KEY=VALUE to match, repeatable (all must match); KEY is " + orList(listFilterKeys)}},
		Description: "List sessions with machine state and installed versions.",
		Extensions:  map[string]any{"x-aliases": []string{"list", "ps"}, "x-watch-format": "ndjson"},
		Effects:     "idempotent", OutputKind: "data", Cardinality: "bounded",
		OutputFields: []schemaField{{Name: "items", Type: "array", Items: &schemaItems{Type: "object", Fields: []schemaField{
			optStr("name"), {Name: "labels", Type: "array", Items: &schemaItems{Type: "string"}}, str("id"), str("backend"), str("machine"), optStr("repo"), optStr("branch"), str("profile"), str("created"),
			boolean("deploy_key"), optStr("sortie_version"), optStr("gauntlet_version"), optStr("microagent_version"),
			str("dir"), optStr("host"),
			optStr("gpu"), {Name: "gpu_count", Type: "integer", Nullable: true}, {Name: "cost_per_hour", Type: "number", Nullable: true},
		}}}},
		Errors: errorsOf(),
	},
	{
		Name: "rm", Description: "Stop the run, release the machine, permanently delete its Grok conversation, and remove the session and deploy key.",
		Effects: "non_idempotent", OutputKind: "data", Cardinality: "single",
		Args: []schemaArg{{Name: "ID", Type: "string[]", Description: "session IDs or names, or Grok agent IDs (bc-...) no session tracks, which need --force; without one, the newest session for this repo, or the only session"},
			{Name: "--dry-run", Type: "boolean", Description: previewHelp}, {Name: "--all", Type: "boolean", Description: "remove every session"},
			{Name: "--force", Short: "-f", Type: "boolean", Description: "remove despite unpushed work, a cloud shell session, or no connection"}},
		OutputFields: []schemaField{{Name: "removed", Type: "array", Items: &schemaItems{Type: "string"}}},
		Errors:       sessionErrors,
		Extensions:   map[string]any{"x-dry-run-output": []schemaField{stringsField("targets"), boolean("dry_run")}, "x-idempotency": "a removed session ID no longer resolves, so a repeat reports not_found"},
	},
	{
		Name: "prune", Args: []schemaArg{previewArg, applyArg}, Extensions: map[string]any{"x-dry-run-output": []schemaField{stringsField("targets"), boolean("dry_run")}}, Description: "Preview or forget archived, cancelled or expired Grok sessions, preserving saved logs.",
		Effects: "idempotent", OutputKind: "data", Cardinality: "single",
		OutputFields: []schemaField{{Name: "removed", Type: "array", Items: &schemaItems{Type: "string"}}},
		Errors:       errorsOf(),
	},
	{
		Name: "doctor", Description: "Check local prerequisites for a backend and profile without starting anything.",
		Effects: "read_only", OutputKind: "data", Cardinality: "single",
		Args: []schemaArg{
			{Name: "--backend", Type: "string", Enum: []string{"agy", "grok", "provider", "runpod", "ssh"}, Description: "backend to check; agy is experimental and requires SORTIE_EXPERIMENTAL_AGY=1 (default: $SORTIE_BACKEND, else the config.yaml context, else grok)"},
			{Name: "--host", Type: "string", Description: "[USER@]HOST[:PORT] for the ssh backend (default: $SORTIE_HOST, else the config.yaml context)"},
			{Name: "--provider", Type: "string", Description: "external provider name for the provider backend (default: $SORTIE_PROVIDER, else the config.yaml context)"},
			{Name: "--profile", Type: "string", Default: "gauntlet", Enum: launchProfiles(), Description: "launch profile to check for"},
			{Name: "--all", Short: "-a", Type: "boolean", Description: "also check other backends, rendezvous, workers and local services"}},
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
		Errors:     errorsOf(),
		Outcomes:   []string{"update_available"},
		Extensions: map[string]any{"x-aliases": []string{"upgrade"}},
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

// schemaIndex returns the position of command, which may be an alias, in schemaCommands, or -1.
func schemaIndex(command string) int {
	return slices.IndexFunc(schemaCommands, func(c schemaCommand) bool {
		aliases, _ := c.Extensions["x-aliases"].([]string)
		return c.Name == command || slices.Contains(aliases, command)
	})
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
			"x-remote-exit-status": "wait, exec, ssh and a managed run (--rm, --timeout, --ttl, --publish or --download) exit with the remote command's status (0-255), which can equal any code above",
			"x-non-interactive":    "put -o json before the command; pass explicit ID or --name; use run -d (or --rm/--timeout/--ttl/--download) without a TTY, exec ID -- CMD for commands, logs/events --follow=false and stats --no-stream for snapshots, and inspect for read-only state",
		},
	})
}
