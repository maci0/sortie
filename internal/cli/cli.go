// Package cli handles Sortie dispatch, flags, launch, rollback and all subcommands.
// It imports every lower package. None imports cli.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/maci0/sortie/internal/backend"
	"github.com/maci0/sortie/internal/gitrepo"
	"github.com/maci0/sortie/internal/remote"
	"github.com/maci0/sortie/internal/retry"
	"github.com/maci0/sortie/internal/session"
	"github.com/maci0/sortie/internal/textbound"
	"github.com/maci0/sortie/internal/vm"
)

// defaultBackend is used when --backend, SORTIE_BACKEND and config.yaml name none.
const defaultBackend = "grok"

const usage = `sortie: start a remote machine and run a launch profile on it over SSH

EXAMPLES
  sortie run gauntlet review -r project
                                       run gauntlet on this repo's branch, attached
  sortie run shell                     a disposable VM with a shell
  sortie -o json run -d --keep --no-hold shell
                                       detached zero-token cloud VM with JSON output
  sortie run -d -e K0S_TOKEN k0s       join a k0s cluster as a worker

RUN AND FOLLOW
  sortie run [OPTIONS] PROFILE [ARGS...]
                                       start a machine, run a profile, attach (see run --help)
  sortie ls|list|ps [OPTIONS]          list sessions, machine state and installed versions
  sortie attach [ID]                   reattach to the run (detach: Ctrl-b d)
  sortie logs [OPTIONS] [ID]           show or follow the run log
  sortie wait [OPTIONS] [ID]           block until the profile exits; exit with its status
  sortie exec [OPTIONS] ID|-- COMMAND...
                                       run one command on the machine, exit with its status
  sortie ssh [ID|--] [COMMAND...]      shell, or one command, on the machine
  sortie start|stop|restart [ID...]    control workloads on their existing machines
  sortie rm [-f] [--dry-run] [ID... | AGENT... | --all]
                                       stop the run, release the machine, delete its deploy key
  sortie profiles                      list built-in profiles and environment keys
  sortie gpus [OPTIONS]                rank RunPod GPUs by price, VRAM, compute and value

INSPECT
  sortie status [ID]                   show machine and profile state (may resume Grok)
  sortie inspect [OPTIONS] [ID]        read state and resource inventory without resuming
  sortie health [ID]                   check profile readiness
  sortie top [ID]                      list processes by CPU use
  sortie stats [OPTIONS] [ID | --all]  sample resources or use --watch for a dashboard
  sortie usage [--watch] [ID | --all]  show Grok token/cache use or RunPod pod cost
  sortie snapshot [ID]                 show recorded environment versions
  sortie history [--since DUR] [ID]    list recorded lifecycle events
  sortie timeline [--since DUR] [ID]   draw when sessions launched, ran and ended
  sortie events [--follow=false] [ID]  follow local lifecycle events
  sortie audit [OPTIONS] [ID]          list the sortie commands run here, by whom and their result
  sortie journal [ID]                  inspect local operation records
  sortie diagnose [ID]                 write a private support bundle

FILES AND GIT
  sortie cp [-r|--resume] SOURCE DEST  copy files between this host and a session
  sortie sync ID LOCAL REMOTE          upload changed files incrementally
  sortie artifacts ls [ID] | pull ID DEST
                                       list or collect script artifacts
  sortie export ID DEST                download the artifacts directory
  sortie archive save|ls|prune         save, list or prune local artifacts
  sortie cache-save ID [REMOTE...]     save build caches for another run
  sortie pull [ID]                     fetch a gauntlet run's commits and uncommitted work
                                       (sortie-ID/wip)
  sortie diff [ID]                     show tracked changes since Gauntlet launched

MACHINES
  sortie port [ID] LOCAL:REMOTE        forward a loopback port through SSH
  sortie mux start|status|stop         run or inspect the local SSH connection multiplexer
  sortie libvirt [--ui]                show and control sessions in virt-manager and virsh
  sortie screenshot [ID] FILE          save the current VNC frame as a PNG file
  sortie rename ID NAME                change a local session name
  sortie resume [ID...]                resume cloud agents or start stopped RunPod pods
  sortie pause [ID...]                 pause Grok agent turns or stop RunPod pods
  sortie keepalive [OPTIONS] ID...     keep cloud agents active until interrupted
  sortie service install|uninstall|status|run
                                       keep --no-hold Grok VMs awake in the background
  sortie git-login [ID...]             renew the GitHub login of Grok VMs if it has expired
  sortie prune [--dry-run | --yes]     preview or forget archived, cancelled or expired Grok
                                       sessions and delete their deploy keys
  sortie recover --scan | ID           find untracked Grok agents, finish an interrupted launch or
                                       save a run log
  sortie session export|import|recover
                                       export, import or recover sessions

FLEETS
  sortie compose [OPTIONS] ACTION      manage a sortie.yaml project
  sortie batch [OPTIONS] ACTION        run an action on matching sessions
  sortie reconcile [OPTIONS]           preview or replace opted-in workers
  sortie supervisor status|start|enable|disable
                                       inspect, restart or enable monitors
  sortie lock PROFILE                  print a Compose profile script digest

NOMAD
  sortie nomad start|status|logs|stop  manage the local Nomad server
  sortie job ACTION                    submit, follow or stop Nomad jobs
  sortie node ACTION                   list, drain or sample Nomad workers
  sortie drain ID                      drain a managed Nomad worker

SETUP AND LOCAL STATE
  sortie doctor [OPTIONS]              check local prerequisites for a backend and profile
  sortie context ls|show|use           manage backend defaults
  sortie config [validate|view|--file PATH]
                                       check defaults or preview Compose
  sortie budget [OPTIONS]              report machine hours and USD spend or set launch limits
  sortie cache ls|prune                list or prune release binaries
  sortie system df|orphans|prune|prune-boot
                                       inspect state, prune release caches or remove boot rendezvous
  sortie info                          show local capabilities and session count
  sortie agent status|events|metrics|stop [ID]
                                       inspect or control the opt-in resident sortie-agent daemon
  sortie update|upgrade [--check]      replace this binary with the latest checksum-verified release
  sortie skill install [--force] [DIRECTORY]
                                       install or update the bundled agent guide
  sortie completion SHELL              print a shell completion script
  sortie manager                       run the latest Sortie Manager and open the browser
  sortie schema [COMMAND]              print the capability document (clispec.dev, JSON)
  sortie version|--version|-v          print the version
  sortie help [COMMAND]                show help for the whole CLI or one command
  sortie help TYPE NAME                describe a profile, backend or rendezvous

Use an ID or a session name. ID defaults to the newest session for the current repo; outside a repo,
to the only session if there is just one.

GLOBAL FLAGS (before the command)
  -h, --help           show help (try sortie COMMAND --help)
  -o, --output=FMT     auto, text or json (default auto, which is text); json prints one JSON
                       document for data commands and errors as JSON on stderr. Logs and remote
                       command output stay raw.

Listings leave out columns without a value and, on a narrow terminal, columns that do not fit.
Use -o json for every field.

For scripts and agents: put -o json before the command, pass -d (or --rm/--timeout) to run without a
TTY, use exec ID -- CMD for one command, logs/events --follow=false and stats --no-stream for
snapshots, inspect for read-only state (status may resume an idle Grok agent), and sortie schema
[COMMAND] for the machine-readable specification.

ENVIRONMENT
  SORTIE_BACKEND       default backend (grok, provider, runpod, ssh, or experimental agy;
                       case-insensitive); when unset, the config.yaml context, else grok
  SORTIE_EXPERIMENTAL_AGY
                       set 1/true to opt in to the experimental agy backend (Antigravity enforces
                       agent-environment quotas and its remote agent declines SSH setup)
  SORTIE_NO_HOLD       set 1/true to default Grok launches to --no-hold (zero hold tokens;
                       overridden by --hold or --no-hold; default from config.yaml no_hold)
  SORTIE_HOST          default server for the ssh backend, [USER@]HOST[:PORT]; when unset, the
                       config.yaml context
  SORTIE_RESTART_RETRIES
                       on-failure retry budget, 1-20 (default 3)
  SORTIE_PROVIDER      default external provider name for --backend=provider (runs
                       sortie-provider-<NAME>); when unset, the config.yaml context
  SORTIE_RUNPOD_GPU    default GPU spec or alias for --backend=runpod (e.g. "RTX 4090" or auto);
                       when unset, the config.yaml context, else auto
  SORTIE_RUNPOD_GPU_COUNT
                       default GPUs per RunPod pod, 1-8; when unset, the config.yaml context, else 1
  SORTIE_RUNPOD_CLOUD  default RunPod cloud tier (secure or community); when unset, the config.yaml
                       context, else secure
  SORTIE_RUNPOD_IMAGE  default container image for --backend=runpod; when unset, the config.yaml
                       context, else the default RunPod PyTorch image
  SORTIE_NOMAD_*       managed Nomad server settings (see sortie nomad --help)
  SORTIE_SSH_KEY       SSH private key (default ~/.ssh/id_ed25519); cloud backends need it
                       unencrypted (its public half is derived from it); ssh and provider also
                       accept an ssh-agent key (SSH_AUTH_SOCK)
  SORTIE_MUX           local SSH mux socket path, absolute only (default under $XDG_RUNTIME_DIR or
                       session store); set off or 0 to bypass
  SORTIE_AGENT         opt-in guest helper (disabled by default): set 1/true to locate sortie-agent
                       for the remote OS/arch, or an absolute binary path; 0/false/off disables
  SORTIE_AGENT_DAEMON  with SORTIE_AGENT enabled, set 1/true to run the resident sortie-agent daemon
                       (offline supervision, metric/event ring buffers); disabled by default
  SORTIE_ACTOR         name that sortie audit shows for who ran a command (default: the Paseo agent
                       in PASEO_AGENT_ID, else the OS user)
  SSH_AUTH_SOCK        ssh-agent socket for the ssh and provider backends; ignored for cloud
                       backends (a relative value is an error: absolute path only)
  MICROAGENT_CONFIG    microagent config to copy to the machine (default ~/.microagent/config.toml)
  GH_TOKEN, GITHUB_TOKEN
                       GitHub token, else the gh CLI's
  CURSOR_API_KEY       Grok user API key for sortie usage (create one under
                       grok.com/dashboard/api-keys)
  RUNPOD_API_KEY       RunPod API key for --backend=runpod (falls back to ~/.runpod/config.toml)
  XDG_CONFIG_HOME      backend defaults and contexts live in $XDG_CONFIG_HOME/sortie/config.yaml
                       (default ~/.config/sortie/config.yaml; a relative value is an error)
  XDG_STATE_HOME       sessions live in $XDG_STATE_HOME/sortie (default ~/.local/state/sortie; a
                       relative value is an error)
  XDG_CACHE_HOME       release downloads and tailcat relays live in $XDG_CACHE_HOME/sortie (default
                       ~/.cache/sortie on Linux, ~/Library/Caches/sortie on macOS and
                       $LocalAppData/sortie on Windows, where a relative LocalAppData is ignored; a
                       relative XDG_CACHE_HOME is an error)
  TMUX_TMPDIR          directory of the local tmux server for agy launches (default /tmp when unset
                       or missing); the session records it
  NO_COLOR             any value turns off color and bold text on a terminal
  LC_ALL, LC_CTYPE, LANG
                       stats --watch draws graphs unless the first one set lacks UTF-8
  TERM                 terminal type sent to the machine (default xterm-256color when unset or
                       containing whitespace/controls)

EXIT STATUS
  0    success; wait, exec and ssh also exit 0 when the remote command exits 0
  1    an error (see the message on stderr); doctor uses it for a failed check
  2    a usage error: a bad flag or argument, before anything ran
  3    update --check: a newer release is available
  124  wait --timeout expired, or a lifetime expired and cleanup completed
  130  interrupted (Ctrl-C, SIGTERM or a closed terminal)
  Managed run, wait, exec and ssh also pass through remote exit codes.

Docs and issues: https://github.com/maci0/sortie
`

// runUsage is run's help; its verbs are the backend names, the default backend and the profile names.
const runUsage = `Usage: sortie run [OPTIONS] PROFILE [ARGS...]

Start a machine, run PROFILE on it, and attach. OPTIONS go before PROFILE; ARGS after it go to the
profile verbatim: gauntlet's flags, or a script profile's own arguments. Without -d or a managed
wait flag (--rm, --timeout, --ttl, --download), run requires a TTY and attaches. Startup allows 15
minutes for shell and 1 hour for other profiles. Rollback has 2 minutes more. These limits end at
readiness and do not limit the workload or attached session.

  PROFILE              %[3]s

  --upload=LOCAL:REMOTE
                       stage a file or directory before launch (repeatable, new paths only)
  --setup=FILE         run a local Bash script on the machine after uploads and before PROFILE
                       (repeatable, in order; failure ends the launch)
  --download=REMOTE:LOCAL
                       wait and copy results before returning (repeatable, in order, new paths only;
                       keeps the VM)
  -w, --workdir=PATH   absolute working directory for a script or its container
  --pull=POLICY        image pull policy (always, missing or never)
  --connect-attempts=N
                       initial SSH attempts, 1-20 (default 5)
  --restart=POLICY     no (default) or on-failure for a detached script
  --supervise          monitor one detached workload locally (Unix)
  -p, --publish=LOCAL:REMOTE
                       forward a local loopback port to a remote one while waiting
                       (repeatable, distinct local ports)
  --ttl=DUR            deadline from launch, request safe removal on completion or expiry,
                       also after an earlier --timeout
  --timeout=DUR        wait at most DUR for the workload, then request a stop
  --rm                 wait and remove after completion and successful downloads
  --dry-run            preview the launch without contacting a provider
  --replicas=N         launch N sessions (1-256); more than one needs --detach
  --parallel=N         concurrent replica launches (1-32, default 4), needs --replicas
  --name=NAME          unique session name (letter first, then letters, digits, ., _ or -)
  -l, --label=KEY=VALUE
                       searchable metadata, repeatable (no secrets)
  --backend=NAME       %[1]s (default: $SORTIE_BACKEND, else the
                       config.yaml context, else %[2]s); agy is experimental and needs
                       SORTIE_EXPERIMENTAL_AGY=1
  --host=[USER@]HOST[:PORT]
                       server for the ssh backend; its host key must be in ~/.ssh/known_hosts
                       (default: $SORTIE_HOST, else the config.yaml context)
  --provider=NAME      external provider for the provider backend; runs sortie-provider-<NAME>
                       on PATH (default: $SORTIE_PROVIDER, else the config.yaml context)
  --provider-opt=KEY=VALUE
                       provider option passed to provision (repeatable, provider backend only)
  --gpu=SPEC           RunPod GPU type, short alias like "RTX 4090", or auto for best value
                       (default: $SORTIE_RUNPOD_GPU, else the config.yaml context, else auto)
  --gpu-count=N        GPUs per RunPod pod, 1-8
                       (default: $SORTIE_RUNPOD_GPU_COUNT, else the config.yaml context, else 1)
  --runpod-cloud=TIER  secure or community cloud tier for RunPod
                       (default: $SORTIE_RUNPOD_CLOUD, else the config.yaml context, else secure)
  --runpod-image=REF   container image for the RunPod pod (default: $SORTIE_RUNPOD_IMAGE, else
                       the config.yaml context, else RunPod PyTorch)
  --runpod-opt=KEY=VALUE
                       RunPod option (repeatable: disk, volume, datacenter, min-vram, min-vcpu,
                       min-ram, max-price, workload, sort, cuda, template, network-volume)
  --gauntlet-agent=NAME
                       microagent (default) or agy (Gemini Neon, worker login, one loop)
  --env-file=PATH      NAME=VALUE lines exported to gauntlet or a script profile; uploaded over SSH
                       (mode 600), so join tokens never reach the agent prompt or argv;
                       required keys are checked before the machine starts (k0s: K0S_TOKEN,
                       nomad: auto via Tailscale or SORTIE_NOMAD_IP, external via NOMAD_SERVERS;
                       ghrunner: GH_RUNNER_URL and GH_RUNNER_TOKEN; postgres: POSTGRES_PASSWORD;
                       jupyter: JUPYTER_TOKEN; vllm: VLLM_MODEL; code-server: PASSWORD;
                       bench and geekbench: GEEKBENCH_LICENSE_EMAIL and GEEKBENCH_KEY, or neither)
  -e, --env=NAME       add NAME with its value from sortie's environment to the env file
                       (repeatable; wins over an --env-file line); NAME=VALUE is refused, so
                       no value is on sortie's argv
  --image=REF          run the script profile in this container image (docker on the machine,
                       privileged, host network)
  -d, --detach         start the run, print its ID and do not attach
  -i, --interactive, -t, --tty
                       accepted for docker run compatibility; a foreground run attaches a terminal
  --keep               keep a cloud VM alive after the profile exits; --timeout, --publish,
                       --download and --restart=on-failure do the same, unless --ttl or --rm removes
                       the session
  --no-hold            Grok only: end the agent turn once SSH is up (zero hold tokens; default from
                       $SORTIE_NO_HOLD or config.yaml no_hold; needs sortie service, a running
                       keepalive --no-turn or auto-wake)
  --hold               Grok only: keep the agent hold turn even when $SORTIE_NO_HOLD or config.yaml
                       sets no_hold (conflicts with --no-hold)
  --message=TEXT       extra instructions for a cloud agent, carried out after it installs the
                       repository's dependencies and before the profile starts (no secrets: the
                       provider receives it in the agent's prompt)
  --rendezvous=NAME    how a cloud VM reports its address: boot (default on Grok, as tailcat,
                       and the repository's Grok environment starts SSH before the agent acts),
                       tailcat (default on agy, straight to this machine), ntfy (a topic on
                       ntfy.sh, which limits and bans busy IP addresses), gitref (a hidden ref
                       in the private repo) or tailnet (Grok only, requires TS_AUTHKEY on the
                       VM and MagicDNS on the launcher); see docs/rendezvous
  -h, --help           show this help

Examples:
  sortie run -d --keep bench
  sortie -o json run -d --keep --no-hold shell
  sortie run --backend=ssh --host=user@server ./job.sh arg
`

// listUsageBody is ls's help after its usage line, shared with its alias list.
const listUsageBody = ` [OPTIONS]

List all sessions, machine state, deploy keys and installed versions.
Cloud versions come from launch records. SSH refreshes them when reachable. Columns without a value
in any row are left out. On a narrow terminal so are versions, the key, the repository and the age.
Use sortie -o json ps for scripts.

  -a, --all            include all sessions (default, --all=false for running only)
  --sort=KEY           created (newest first), name, backend or profile
  --watch              refresh every 5 seconds and when a Grok agent changes
                       (JSON Lines with -o json)
  -q, --quiet          print IDs only, skip live probes unless filtering by status
  --format=TEMPLATE    print each session through a Go template, text mode, with the JSON fields
                       (ID, Name, Profile, Backend, Machine, Repo, Branch, Created, ...)
  -f, --filter=KEY=VALUE
                       match backend, name, profile, label or status (repeatable, all must match)
  -h, --help           show this help

Examples:
  sortie ps -q -f label=role=worker
  sortie ps --format '{{.ID}} {{.Profile}} {{.Machine}}'
`

const statusUsage = `Usage: sortie status [ID]

Show machine and profile state. This can resume an idle Grok agent; sortie inspect never does. Use
sortie ps to find session IDs.

  -h, --help           show this help

Example: sortie -o json status 20261207-150000
`

// firstWordHelp says how ssh and exec pick a session.
const firstWordHelp = `The first word must be the ID or name of a session. Without an ID, put -- before COMMAND. The
default session is the newest for the current repo or, outside a repo, the only one.`

// cmdUsage is per-command help for commands without a flag.FlagSet: a "Usage: ..." line and a
// short note, printed by every help path (CMD --help, CMD -h, help CMD) instead of the global
// text. wait, rm and update use their FlagSet usage so flag defaults cannot drift; run and doctor
// parse flags by hand, so their entries list them.
var cmdUsage = map[string]string{
	"profiles": "Usage: sortie profiles\n\nList built-in profiles and their required or paired environment keys. Supply paired keys\ntogether or omit both. No machine is started.\n\n  -h, --help           show this help\n\nExample: sortie -o json profiles\n",
	"run":      runUsage,
	"attach":   "Usage: sortie attach [ID]\n\nReattach to a run. Needs a terminal; detach with Ctrl-b d.\n\n" + wrapText(idDefaultHelp, 0) + "\n\n  -h, --help           show this help\n\nExample: sortie attach 20261207-150000\n",
	"ps":       "Usage: sortie ps" + listUsageBody,
	"status":   statusUsage,
	"pull":     "Usage: sortie pull [ID]\n\nFetch a gauntlet run's commits and uncommitted work (sortie-ID/wip).\n\n" + wrapText(idDefaultHelp, 0) + "\n\n  -h, --help           show this help\n\nExample: sortie pull 20261207-150000\n",
	"ssh":      "Usage: sortie ssh [ID|--] [COMMAND...]\n\nShell, or one command, on the machine (in the checkout for the gauntlet profile).\nA shell needs a terminal; COMMAND exits with the remote command's status.\n\n" + firstWordHelp + "\n\n  -h, --help           show this help\n\nExamples:\n  sortie ssh 20261207-150000\n  sortie ssh -- uname -a\n",
	"ls":       "Usage: sortie ls" + listUsageBody,
	"exec":     "Usage: sortie exec [-it] [--git-login] ID|-- COMMAND...\n\nRun one command on the machine (in the checkout for the gauntlet profile) and exit with its status,\nlike docker exec. Same as sortie ssh with a COMMAND; a missing COMMAND is a usage error, never a\nshell.\n\n" + firstWordHelp + "\n\n  -i, --interactive    accepted for docker exec compatibility; stdin is always forwarded\n  -t, --tty            fail without a terminal (a terminal gets a TTY by default)\n  --git-login          first renew an expired GitHub login, see sortie git-login --help\n  -h, --help           show this help\n\nExamples:\n  sortie exec 20261207-150000 uname -a\n  sortie exec -- uname -a\n",
	"list":     "Usage: sortie list" + listUsageBody,
	"prune":    "Usage: sortie prune [--dry-run | --yes]\n\nPreview or forget archived, cancelled or expired Grok sessions and delete their deploy keys. Saved\nlogs are preserved. Previews unless --yes is given.\n\n  --dry-run            " + previewArg.Description + "\n  -y, --yes            " + applyArg.Description + "\n  -h, --help           show this help\n\nExample: sortie prune --yes\n",
	"doctor":   "Usage: sortie doctor [OPTIONS]\n\nCheck local prerequisites for a backend and profile without starting anything.\n\n  --backend=NAME       %s (default: $SORTIE_BACKEND, else the\n                       config.yaml context, else %s); agy is experimental and needs\n                       SORTIE_EXPERIMENTAL_AGY=1\n  --host=[USER@]HOST[:PORT]\n                       server for the ssh backend; its host key must be in ~/.ssh/known_hosts\n                       (default: $SORTIE_HOST, else the config.yaml context)\n  --provider=NAME      external provider for the provider backend\n                       (default: $SORTIE_PROVIDER, else the config.yaml context)\n  --profile=NAME       %s\n  -a, --all            also check other backends, rendezvous, workers and local services\n  -h, --help           show this help\n\nExample: sortie doctor --profile=bench\n",
	"version":  "Usage: sortie version|--version|-v\n\nPrint the version.\n\n  -h, --help           show this help\n\nExample: sortie -o json version\n",
	"schema":   "Usage: sortie schema [COMMAND]\n\nPrint the capability document (https://clispec.dev, version " + clispecVersion + ") as JSON: commands, arguments,\noutput fields, error kinds and exit codes. With COMMAND, only that command's entry.\nNeeds no network, credentials, or session store.\n\n  -h, --help           show this help\n\nExample: sortie schema logs\n",
}

// cmdHelp prints cmdUsage[cmd]. run's and doctor's entries carry format
// verbs (backend names, default, profiles).
func (a *App) cmdHelp(cmd string) {
	text, ok := cmdUsage[cmd]
	if !ok {
		a.help()
		return
	}
	names := strings.Join(launchProfiles(), ", ")
	switch cmd {
	case "run":
		text = fmt.Sprintf(text, strings.Join(backend.Names(), ", "), defaultBackend, wrapText(names+
			"; shell opens a shell, the rest run a script. Or a path containing / to your own script (needs a #! line), like cloud-init user data", flagDescCol))
	case "doctor":
		text = fmt.Sprintf(text, strings.Join(backend.Names(), ", "), defaultBackend,
			wrapText("profile to check for: "+names+" (default gauntlet)", flagDescCol))
	}
	a.printHelp(text)
}

// exitCode carries a process exit status without printing an error.
type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

// usageError signals a bad flag or argument before execution (exit 2).
type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

func usageErrf(format string, args ...any) error { return usageError{fmt.Sprintf(format, args...)} }

// errEmptyID answers an explicit empty ID, such as a script's unset "$ID", which must not select the
// default session.
var errEmptyID = usageError{"empty session ID or name"}

// errUpRemoved answers the removed up command, which run replaced.
var errUpRemoved = usageError{"up was replaced by run: sortie run [OPTIONS] PROFILE [ARGS...], e.g. sortie run gauntlet review -r project (see sortie run --help)"}

// App holds what every command shares.
type App struct {
	Version string
	Out     io.Writer
	Err     io.Writer
	// json is set by -o json: data commands print JSON and Main reports errors as a JSON envelope.
	json bool
	// writeMu serializes concurrent Out/Err writes (SSH stdout/stderr during
	// setup/rollback, resumeWhile vs Interactive/Attach, Env.Log, test buffers).
	writeMu sync.Mutex
	// declined holds the agents resumeAgent has reported as declined.
	declined sync.Map
	// keys is what the parallel removals of one runFleet share; nil gives each rm its own.
	keys *keySweep
	// audit is the command being logged; nil logs nothing.
	audit *auditRun
	Store session.Store
	// storeFromEnv marks Store as session.DefaultStore() (production Main): only
	// then does a relative XDG_STATE_HOME fail commands. An injected Store (tests,
	// simulators) is the chosen location.
	storeFromEnv bool
	// realOut marks Out as the process stdout for the launch terminal check
	// (Main wraps it in a OnceWriter, so comparing Out to os.Stdout fails).
	// Injected writers leave it false and skip the check.
	realOut bool
	// target names the machine in progress lines while several launch at once.
	target string
	// Now supplies session timestamps and ages, defaulting to time.Now. A simulator
	// fixes it so every persisted instant derives from one instant. Monotonic timers
	// (retry, poll, keepalive) use real time unless their own seam is set, so this
	// alone does not replay a run.
	Now func() time.Time
	// TopicReader supplies ntfy-topic entropy; nil uses crypto/rand (via
	// backend.Env). A simulator seeds it so the topic (and the cloud prompt's topic
	// URL) reproduces; never seeded in production.
	TopicReader io.Reader
	// Sleep overrides `wait` and all retry.Do backoffs (GitHub, SSH dial, grok RPC)
	// for virtual-time replay; nil uses real timers. ctx cancellation always wins.
	Sleep func(ctx context.Context, d time.Duration) error
}

// syncWriter serializes concurrent writes to a shared sink: ssh copies
// stdout/stderr from separate goroutines, so one raw writer for both races.
type syncWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (s syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// errWriter returns a.Err guarded for concurrent SSH-copy writes.
func (a *App) errWriter() io.Writer {
	if a.Err == nil {
		return io.Discard
	}
	return syncWriter{mu: &a.writeMu, w: a.Err}
}

// writeErrLocked writes s to a.Err under writeMu. resumeWhile's goroutine and
// streamCmd's SSH copy (via errWriter, the same lock) can write a.Err concurrently;
// the lock keeps a non-goroutine-safe sink (bytes.Buffer) intact.
func (a *App) writeErrLocked(s string) {
	// Discard a nil sink (an App built without Err, as errWriter tolerates):
	// fmt.Fprint on a nil writer panics, and resumeAgent writes from its own
	// goroutine, where that panic ends the process.
	if a.Err == nil {
		return
	}
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	fmt.Fprint(a.Err, a.errText(s))
}

// now uses the App clock or defaults to wall time.
func (a *App) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// sleep waits d through App.Sleep, or a real timer when unset.
func (a *App) sleep(ctx context.Context, d time.Duration) error {
	if a.Sleep != nil {
		return a.Sleep(ctx, d)
	}
	return retry.Sleep(ctx, d)
}

// sleepOr is sleep that wake ends early. woken tells which happened.
func (a *App) sleepOr(ctx context.Context, d time.Duration, wake <-chan struct{}) (woken bool, err error) {
	if a.Sleep == nil {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-wake:
			return true, ctx.Err()
		case <-ctx.Done():
			return false, ctx.Err()
		case <-t.C:
			return false, nil
		}
	}
	pause, cancel := context.WithCancel(ctx)
	defer cancel()
	slept := make(chan error, 1)
	go func() { slept <- a.sleep(pause, d) }()
	select {
	case <-wake:
		cancel()
		<-slept
		return true, ctx.Err()
	case err := <-slept:
		return false, err
	}
}

// Main runs one command line and returns the process exit status.
func Main(version string, args []string) int {
	ends := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) { // nohup
		ends = append(ends, syscall.SIGHUP) // a closed terminal must not skip a launch's rollback
	}
	ctx, stop := signal.NotifyContext(context.Background(), ends...)
	defer stop()
	if dir, err := cacheDir(); err == nil { // a command that needs the directory reports the error
		vm.CacheRelays(filepath.Join(dir, "relays.json"))
	}
	if os.Args[0] == monitorName {
		return monitorMain(ctx, args)
	}
	if os.Args[0] == supervisor {
		return superviseNomad(ctx, args)
	}
	if os.Args[0] == muxProcessName {
		return muxMain(ctx, args)
	}
	outW := textbound.NewOnceWriter(os.Stdout)
	a := &App{Version: version, Out: outW, Err: os.Stderr, Store: session.DefaultStore(), storeFromEnv: true, realOut: true}
	end := a.auditCommand(args)
	code := a.exit(ctx, a.dispatch(ctx, args), outW.Err())
	end(code)
	return code
}

// exit reports err, or a failed stdout write (werr), and returns the process exit status.
func (a *App) exit(ctx context.Context, err, werr error) int {
	var code exitCode
	switch {
	case err == nil:
		// Data that never reached stdout (closed fd, full disk) is not success:
		// help, version, ls etc. ignore their Fprint errors, so the recorder is the
		// only witness. A failed command keeps its own code/message below.
		if werr != nil {
			return a.report(kindIO, 1, "write stdout: "+textbound.RedactFSErr(werr).Error())
		}
		// status/ls render cancelled probes as "unknown" and return nil;
		// an interrupt still exits 130, never 0.
		if errors.Is(ctx.Err(), context.Canceled) {
			return a.report(kindInterrupted, 130, "interrupted")
		}
		return 0
	case errors.As(err, &code):
		// A remote exit status (wait, ssh) or an outcome: no error to report unless stdout failed.
		if werr != nil {
			return a.report(kindIO, 1, "write stdout: "+textbound.RedactFSErr(werr).Error())
		}
		return int(code)
	}
	kind, exit := errorKindOf(err)
	msg := errorText(err)
	var warning launchDiagnostic
	switch {
	case kind == kindInterrupted && !errors.As(err, &warning):
		msg = "interrupted"
	case kind == kindInternal && werr != nil && errors.Is(err, werr):
		kind = kindIO
	case kind == kindInternal && errors.Is(ctx.Err(), context.Canceled):
		// A child process killed by Ctrl-C returns its exit state, not ctx's error. Keep the
		// message: it may name a failure the interrupt did not cause.
		kind, exit = kindInterrupted, 130
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok && msg != "interrupted" {
		var lines, texts []string
		for _, e := range joined.Unwrap() {
			lines = append(lines, e.Error())
			texts = append(texts, errorText(e))
		}
		if strings.Join(lines, "\n") == err.Error() { // errors.Join, not a message built from several errors
			return a.report(kind, exit, texts...)
		}
	}
	return a.report(kind, exit, msg)
}

// report prints errors on stderr, sanitized, and returns exit. In text mode each is one line, or on
// a terminal keeps its line breaks and indents the lines after the first, so that remote output
// cannot pass for a message of sortie. Under -o json they are one JSON error envelope.
func (a *App) report(kind string, exit int, msgs ...string) int {
	a.audit.failed(kind)
	for i, msg := range msgs {
		msg = textbound.Snippet(textbound.RedactHome(msg))
		msgs[i] = textbound.SingleLine(msg)
		if a.json {
			continue
		}
		if a.errWidth() == 0 {
			msg = msgs[i]
		}
		fmt.Fprint(a.Err, a.errText("sortie: "+strings.ReplaceAll(msg, "\n", "\n  ")+"\n"))
	}
	if !a.json {
		return exit
	}
	msg := strings.Join(msgs, "; ")
	type envelope struct {
		Kind    string `json:"kind"`
		Message string `json:"message"`
	}
	b, err := json.Marshal(struct {
		Error envelope `json:"error"`
	}{envelope{kind, msg}})
	if err != nil { // two strings always marshal; keep the text line if that ever changes
		fmt.Fprintln(a.Err, "sortie:", msg)
		return exit
	}
	fmt.Fprintln(a.Err, string(b))
	return exit
}

func (a *App) dispatch(ctx context.Context, args []string) (err error) {
	// Mirror the injected clock and sleep into the package-level seams (dial, grok
	// RPC, lock) whose call sites carry no App/Env, so a simulated run steps every
	// retry backoff on virtual time (the GitHub client gets WithSleep per
	// construction). Nil in production keeps the real timers.
	vm.SetDialSleep(a.Sleep)
	backend.SetRPCSleep(a.Sleep)
	backend.SetRPCNow(a.Now)
	backend.SetLockClock(a.Now, a.Sleep)
	args, err = a.parseGlobalFlags(args)
	if err != nil {
		return err
	}
	cmd, rest := "", args
	if len(args) > 0 {
		cmd, rest = args[0], args[1:]
	}
	if cmd == "up" {
		return errUpRemoved
	}
	if cmd == "--version" || cmd == "-version" || cmd == "-v" {
		cmd = "version"
	}
	defer func() { err = withHelpHint(cmd, err) }()
	// -o/--output is documented before the command (schema global_args): after a known
	// command, name the global flag instead of calling it unknown. An unknown command
	// token is never echoed and falls through to unknownCommandErr.
	if slices.Contains(commandNames, cmd) {
		if tok, ok := misplacedGlobalOutput(cmd, rest); ok {
			return usageErrf("%s is a global flag; put it before the command (sortie -o json %s)", tok, cmd)
		}
	}
	// Reject relative XDG_STATE_HOME for store-backed commands and configure SORTIE_MUX
	// after global flags are parsed (help/version/update/doctor exempt; `run` checks
	// XDG_STATE_HOME after parseRunFlags so usage/--help wins).
	localConfig := cmd == "config" && (len(rest) == 1 && (rest[0] == "validate" || rest[0] == "view") || len(rest) == 2 && rest[0] == "--" && (rest[1] == "validate" || rest[1] == "view"))
	localSystem := cmd == "system" && len(rest) > 0 && (rest[0] == "prune" || rest[0] == "prune-boot")
	// Only cmd's own help token skips the check: one that is data, as in exec ID df -h, does not.
	cmdHelp := slices.ContainsFunc(optionsOf(cmd, rest), isHelpToken) ||
		cmd == "batch" && len(rest) >= 2 && rest[0] == "exec" && isHelpToken(rest[1])
	if a.storeFromEnv && !localConfig && !localSystem && !cmdHelp {
		if storeBackedCmd(cmd) {
			if err := session.StateDirErr(); err != nil {
				return err
			}
		}
		if storeBackedCmd(cmd) || cmd == "run" {
			if err := configureMuxFromEnv(); err != nil {
				return err
			}
		}
	}
	if cmd == "help" && anyHelpArg(rest) { // help CMD --help is help CMD
		rest = slices.DeleteFunc(slices.Clone(rest), isHelpToken)
	}
	fn, extra := extraHandlers[cmd]
	flagless := takesNoFlags(cmd)
	// Flag-owning commands parse --help through their FlagSet so valued flags (e.g. --format -h)
	// do not lose their value; flagless commands have no valued flags, so any --help before "--" wins.
	if (extra || flagless) && (isHelpArg(rest) || flagless && anyHelpArg(rest)) {
		a.cmdHelp(cmd)
		return nil
	}
	if flagless {
		operands, help, err := a.noFlags(cmd, rest)
		if help || err != nil {
			return err
		}
		if cmd != "completion" || first(operands) != "candidates" { // candidates takes the "--" itself
			rest = operands
		}
	}
	if extra {
		return fn(a, ctx, rest)
	}
	switch cmd {
	case "logs":
		return a.logs(ctx, rest)
	case "attach", "status", "pull":
		if len(rest) > 1 {
			return usageErrf("%s: expected at most one session ID", cmd)
		}
		switch cmd {
		case "attach":
			return a.withSession(ctx, rest, func(s *session.Session) error { return a.attach(ctx, s) })
		case "status":
			return a.withSession(ctx, rest, func(s *session.Session) error { return a.status(ctx, s, true) })
		default:
			return a.withSession(ctx, rest, func(s *session.Session) error { return a.pull(ctx, s) })
		}
	case "ssh":
		return a.ssh(ctx, rest, false)
	case "exec":
		return a.ssh(ctx, rest, true)
	case "wait":
		return a.wait(ctx, rest)
	case "ls", "list", "ps":
		if isHelpArg(rest) {
			a.cmdHelp(cmd)
			return nil
		}
		return a.list(ctx, cmd, rest...)
	case "profiles":
		if len(rest) > 0 {
			return usageErrf("profiles takes no arguments")
		}
		return a.profiles()
	case "prune":
		fs := flag.NewFlagSet("prune", flag.ContinueOnError)
		dry := fs.Bool("dry-run", false, "preview")
		yes := fs.Bool("yes", false, "apply")
		fs.BoolVar(yes, "y", false, "short for --yes")
		help, err := a.parseNoArgs(fs, rest, "prune takes no arguments")
		if help || err != nil {
			return err
		}
		apply, err := previewChoice(fs, *yes, *dry)
		if err != nil {
			return err
		}
		return a.prune(ctx, !apply)
	case "rm":
		return a.remove(ctx, rest)
	case "doctor":
		return a.doctor(ctx, rest)
	case "update", "upgrade":
		return a.update(ctx, cmd, rest)
	case "version":
		if len(rest) > 0 {
			return usageErrf("version takes no arguments")
		}
		if a.json {
			return a.emit(struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			}{"sortie", a.Version})
		}
		fmt.Fprintln(a.Out, "sortie", a.Version)
		return nil
	case "schema":
		return a.schema(rest)
	case "help":
		if len(rest) == 2 {
			if topicNames(rest[0]) != nil {
				return a.topicHelp(rest[0], rest[1])
			}
			if i := schemaIndex(rest[0]); i >= 0 {
				if j := slices.IndexFunc(schemaCommands[i].Args, func(arg schemaArg) bool { return arg.Name == "ACTION" }); j >= 0 && slices.Contains(schemaCommands[i].Args[j].Enum, rest[1]) {
					return a.dispatch(ctx, []string{rest[0], rest[1], "--help"})
				}
			}
		}
		if len(rest) > 1 {
			return usageErrf("help expects at most one command")
		}
		if len(rest) == 1 {
			if names := topicNames(rest[0]); names != nil {
				return usageErrf("help %s needs a NAME: %s", rest[0], strings.Join(names, ", "))
			}
			if rest[0] == "help" {
				a.help()
				return nil
			}
			if rest[0] == "up" {
				return errUpRemoved
			}
			if _, ok := cmdUsage[rest[0]]; ok {
				a.cmdHelp(rest[0])
				return nil
			}
			switch rest[0] {
			case "logs", "wait", "rm", "update", "upgrade":
				// FlagSet owners: `help CMD` is exactly `CMD --help`.
				return a.dispatch(ctx, []string{rest[0], "--help"})
			default:
				return unknownCommandErr(rest[0])
			}
		}
		a.help()
		return nil
	case "-h", "--h", "-help", "--help":
		if len(rest) == 0 {
			a.help()
			return nil
		}
		return a.dispatch(ctx, append([]string{"help"}, rest...))
	case "run":
		return a.run(ctx, rest)
	case "":
		if len(args) > 0 { // an unset "$COMMAND" must not pass for success
			return unknownCommandErr(cmd)
		}
		a.help()
		return nil
	}
	if name, _, _ := strings.Cut(cmd, "="); isHelpToken(cmd) || name == "--version" || name == "-version" || name == "-v" {
		return usageErrf("%s takes no value (see sortie --help)", name) // the bare spellings are dispatched above
	}
	if isFlagArg(cmd) && cmd != "--" {
		// Not echoed: the name may be free-form text.
		return usageErrf("unknown flag before the command (see sortie --help)")
	}
	return unknownCommandErr(cmd)
}

// takesNoFlags reports whether cmd declares no flags in the schema, so any flag before "--" is an
// error. ssh is left out: its operands include a remote command line.
func takesNoFlags(cmd string) bool {
	return cmd != "ssh" && slices.ContainsFunc(schemaCommands, func(c schemaCommand) bool {
		return c.Name == cmd && !slices.ContainsFunc(c.Args, func(arg schemaArg) bool { return isFlagArg(arg.Name) })
	})
}

// setUsage gives fs a Usage printing the usage line, the note's description, the flag defaults and
// the note's optional example, which follows a blank line. parseFlagsErr captures and prints it for
// help.
func (a *App) setUsage(fs *flag.FlagSet, line, note string) {
	fs.Usage = func() {
		about, example, _ := strings.Cut(note, "\n\n")
		fmt.Fprintf(fs.Output(), "Usage: %s\n\n%s\n\n", line, about)
		printFlagDefaults(fs)
		if example != "" {
			fmt.Fprintf(fs.Output(), "\n%s\n", example)
		}
	}
}

// flagDescCol aligns flag descriptions across command help.
const flagDescCol = 23

// printFlagDefaults lists fs's flags in the layout of run's and doctor's help: --name=VALUE, the
// description at flagDescCol, a one-letter flag whose usage is "short for --NAME" folded into
// that flag's line, then -h, --help.
func printFlagDefaults(fs *flag.FlagSet) {
	out := fs.Output()
	shorts := map[string]string{} // long name -> one-letter alias
	fs.VisitAll(func(f *flag.Flag) {
		if long, ok := strings.CutPrefix(f.Usage, "short for --"); ok && len(f.Name) == 1 {
			shorts[long] = f.Name
		}
	})
	line := func(left, desc string) {
		if left = "  " + left; len(left)+2 > flagDescCol {
			fmt.Fprintln(out, left)
			left = ""
		}
		fmt.Fprintf(out, "%-*s%s\n", flagDescCol, left, wrapText(desc, flagDescCol))
	}
	fs.VisitAll(func(f *flag.Flag) {
		if long, ok := strings.CutPrefix(f.Usage, "short for --"); ok && shorts[long] == f.Name {
			return
		}
		value, desc := flag.UnquoteUsage(f)
		if _, ok := f.Value.(*durationValue); ok {
			value = "dur"
		}
		left := "--" + f.Name
		if value != "" {
			left += "=" + strings.ToUpper(value)
		}
		if s := shorts[f.Name]; s != "" {
			left = "-" + s + ", " + left
		}
		if value != "" && f.DefValue != "" && f.DefValue != "0" && f.DefValue != "0s" {
			desc += " (default " + f.DefValue + ")"
		}
		line(left, desc)
	})
	line("-h, --help", "show this help")
}

// isHelpArg reports whether the first argument is a help token (isHelpToken), so
// `CMD -help` helps on every command instead of falling through to a launch.
func isHelpArg(args []string) bool {
	return len(args) > 0 && isHelpToken(args[0])
}

// storeBackedCmd reports whether cmd needs the session store (and so the
// dispatch-time XDG_STATE_HOME gate). Help spellings as cmd are not listed:
// dispatch handles them without the store.
func storeBackedCmd(cmd string) bool {
	if _, ok := extraHandlers[cmd]; ok {
		return cmd != "manager" && cmd != "skill" && cmd != "completion" && cmd != "context" && cmd != "cache" && cmd != "lock" && cmd != "gpus"
	}
	switch cmd {
	case "attach", "logs", "ps", "status", "pull", "ssh", "exec", "wait", "ls", "list", "rm", "prune":
		return true
	}
	return false
}

// isHelpToken reports whether arg is a spelling the FlagSet commands (wait, rm,
// update) treat as flag.ErrHelp: -h, --h, -help or --help, each with an optional
// "=value" the flag package discards. Hand-parsed commands accept the same set, so
// `CMD --help=x` and `CMD --h` show help (stdout, exit 0) on every command.
// "--helpfoo" and "-he" are ordinary flag arguments.
func isHelpToken(arg string) bool {
	name, _, _ := strings.Cut(arg, "=")
	return name == "-h" || name == "--h" || name == "-help" || name == "--help"
}

// anyHelpArg reports whether any argument before a "--" terminator is a help
// token. Every command honors help anywhere flags may appear, except those that take a command line:
// ssh and exec parse options only before the first word, so a remote command's -h stays data.
func anyHelpArg(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if isHelpToken(arg) {
			return true
		}
	}
	return false
}

// isFlagArg reports whether arg is "-" plus at least one character; a bare "-" is
// an ordinary argument. "--" also matches, so callers strip it (stripDoubleDash) first.
func isFlagArg(arg string) bool { return len(arg) > 1 && arg[0] == '-' }

// hasDoubleDash reports whether args opens with the "--" terminator, after
// which no argument is a flag.
func hasDoubleDash(args []string) bool { return len(args) > 0 && args[0] == "--" }

// stripDoubleDash drops a leading "--" terminator, as flag.FlagSet does
// for wait, rm and update.
func stripDoubleDash(args []string) []string {
	if hasDoubleDash(args) {
		return args[1:]
	}
	return args
}

// inspectFlags sees each FlagSet before it parses. A test compares its defaults with the schema.
var inspectFlags = func(*flag.FlagSet) {}

// parseFlagsErr parses fs with output captured so help prints once to stdout (help=true, exit 0). A
// parse error is a usage error (exit 2) naming the flag and the command's help.
func (a *App) parseFlagsErr(fs *flag.FlagSet, args []string) (bool, error) {
	help, _, err := a.parseFlagsErrStop(fs, args)
	return help, err
}

func (a *App) parseFlagsErrStop(fs *flag.FlagSet, args []string) (help, stoppedAtDoubleDash bool, err error) {
	var buf bytes.Buffer
	fs.SetOutput(&buf)
	inspectFlags(fs)
	if text, ok := cmdUsage[fs.Name()]; ok {
		fs.Usage = func() { fmt.Fprint(fs.Output(), text) }
	}
	args, stoppedAtDoubleDash = splitShortFlagsStop(fs, args)
	err = fs.Parse(args)
	if err == nil {
		err = emptyValueFlag(fs)
	}
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			if _, ok := cmdUsage[fs.Name()]; ok {
				a.cmdHelp(fs.Name())
				return true, false, nil
			}
			a.printHelp(buf.String())
			return true, false, nil
		}
		return false, false, usageErrf("%s (see sortie %s --help)", flagErrorText(fs, args, err), fs.Name())
	}
	return false, stoppedAtDoubleDash, nil
}

// emptyValueFlag refuses an explicit empty --file, --template or --format, such as a script's unset
// variable, which must not select the default. The error reads as for a missing value.
func emptyValueFlag(fs *flag.FlagSet) (err error) {
	fs.Visit(func(f *flag.Flag) {
		long := f.Name
		if name, ok := strings.CutPrefix(f.Usage, "short for --"); ok {
			long = name
		}
		if slices.Contains([]string{"file", "template", "format"}, long) && f.Value.String() == "" {
			err = errors.New("flag needs an argument: -" + f.Name)
		}
	})
	return err
}

// flagErrorText is the flag package's message with each flag spelled as in args and a near match for
// an unknown one.
func flagErrorText(fs *flag.FlagSet, args []string, err error) string {
	dashes := func(name string) string { return typedFlag(name, args) }
	msg := err.Error()
	if name, ok := strings.CutPrefix(msg, "flag provided but not defined: -"); ok {
		if misplaced := misplacedOption(fs.Name(), name, args); misplaced != "" {
			return misplaced
		}
		var names []string
		fs.VisitAll(func(f *flag.Flag) {
			if len(f.Name) > 1 {
				names = append(names, f.Name)
			}
		})
		msg = "unknown flag " + dashes(name)
		if near := closest(name, names); near != "" && len(name) > 2 {
			msg += "; did you mean --" + near + "?"
		}
		return msg
	}
	if name, ok := strings.CutPrefix(msg, "flag needs an argument: -"); ok {
		return dashes(name) + " needs a value"
	}
	if strings.HasPrefix(msg, "bad flag syntax: ") {
		return "bad flag syntax" // the rest is the whole argument, value included
	}
	for _, sep := range []string{" for flag -", " for -"} { // the second is for booleans
		head, tail, ok := strings.Cut(msg, sep)
		if !ok {
			continue
		}
		name, rest, _ := strings.Cut(tail, ":")
		if rule := valueRule(fs.Lookup(name)); rule != "" && !strings.HasSuffix(rest, "value out of range") {
			return dashes(name) + " expects " + rule
		}
		return head + " for " + dashes(name) + ":" + rest
	}
	return msg
}

// splitShortFlags splits combined one-letter flags (-aq into -a -q) and attached values (-n3 into
// -n 3), which the flag package does not accept. It stops where flag parsing stops.
func splitShortFlags(fs *flag.FlagSet, args []string) []string {
	out, _ := splitShortFlagsStop(fs, args)
	return out
}

func splitShortFlagsStop(fs *flag.FlagSet, args []string) ([]string, bool) {
	isBool := func(f *flag.Flag) bool {
		b, ok := f.Value.(interface{ IsBoolFlag() bool })
		return ok && b.IsBoolFlag()
	}
	var out []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" || !isFlagArg(arg) {
			return append(out, args[i:]...), arg == "--"
		}
		name, _, inline := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-"), "=")
		last := fs.Lookup(name)
		split := []string{arg}
		if last == nil && !strings.HasPrefix(arg, "--") && !isHelpToken(arg) {
			split = nil
			for j, c := range arg[1:] {
				last = fs.Lookup(string(c))
				if last == nil {
					split = []string{arg}
					break
				}
				split = append(split, "-"+string(c))
				if value := arg[1+j+len(string(c)):]; value != "" && !isBool(last) {
					split = append(split, strings.TrimPrefix(value, "="))
					last = nil // it has its value
					break
				}
			}
		}
		out = append(out, split...)
		if last != nil && !inline && !isBool(last) && i+1 < len(args) {
			i++
			out = append(out, args[i])
		}
	}
	return out, false
}

// parseMixed is parseFlagsErr for commands whose options may also follow their operands, which it
// returns. "--" ends the options.
func (a *App) parseMixed(fs *flag.FlagSet, args []string) (operands []string, help bool, err error) {
	for {
		var stoppedAtDoubleDash bool
		if help, stoppedAtDoubleDash, err = a.parseFlagsErrStop(fs, args); help || err != nil {
			return nil, help, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return operands, false, nil
		}
		if stoppedAtDoubleDash {
			return append(operands, rest...), false, nil
		}
		operands, args = append(operands, rest[0]), rest[1:]
	}
}

// noFlags returns the operands of a command or action that takes no flags. "--" ends the options.
func (a *App) noFlags(cmd string, args []string) ([]string, bool, error) {
	return a.parseMixed(flag.NewFlagSet(cmd, flag.ContinueOnError), args)
}

func flagWasSet(fs *flag.FlagSet, names ...string) bool {
	found := false
	fs.Visit(func(f *flag.Flag) {
		if slices.Contains(names, f.Name) {
			found = true
		}
	})
	return found
}

func (a *App) parseNoArgs(fs *flag.FlagSet, args []string, msg string) (help bool, err error) {
	extra, help, err := a.parseMixed(fs, args)
	if help || err != nil {
		return help, err
	}
	if len(extra) != 0 {
		return false, usageErrf("%s", msg)
	}
	return false, nil
}

func (a *App) parseExact(fs *flag.FlagSet, args []string, n int, msg string) (operands []string, help bool, err error) {
	operands, help, err = a.parseMixed(fs, args)
	if help || err != nil {
		return nil, help, err
	}
	if len(operands) != n {
		return nil, false, usageErrf("%s", msg)
	}
	return operands, false, nil
}

// launchProfiles are the names run's PROFILE and doctor's --profile take: every profile but custom,
// which a script path selects.
func launchProfiles() []string {
	return slices.DeleteFunc(remote.Profiles(), func(p string) bool { return p == remote.ProfileCustom })
}

func (a *App) help() {
	a.printHelp(usage)
}

// withSession resolves the one optional ID argument a command takes; dispatch
// refuses a second one.
func (a *App) withSession(ctx context.Context, args []string, fn func(*session.Session) error) error {
	id := first(args)
	if len(args) > 0 && id == "" {
		return errEmptyID
	}
	if id != "" && !session.ValidID(id) && !session.ValidName(id) {
		return usageErrf("invalid session id")
	}
	s, err := a.resolve(ctx, id)
	if err != nil {
		return err
	}
	return fn(s)
}

// resolveCtxTop is resolve's repo-top lookup, a var so a test can prove the
// explicit-id path never calls (or hangs on) it.
var resolveCtxTop = gitrepo.TopCtx

func (a *App) resolve(ctx context.Context, id string) (*session.Session, error) {
	s, err := a.findSession(ctx, id)
	if err == nil {
		a.audit.touch(s.ID)
	}
	return s, err
}

func (a *App) findSession(ctx context.Context, id string) (*session.Session, error) {
	// An explicit id skips the git lookup, so a broken/hung git (or cancelled
	// ctx) cannot block a command that named its session.
	if id != "" {
		if !session.ValidID(id) {
			if !session.ValidName(id) {
				return nil, usageErrf("invalid session id or name")
			}
			s, err := a.Store.Named(id)
			if err == nil && s == nil {
				return nil, session.NotFoundError{Msg: "no session with that name (see sortie ls)"}
			}
			return s, err
		}
		return a.Store.Resolve(id, "")
	}
	top, err := resolveCtxTop(ctx)
	if err != nil {
		top = enclosingRepo()
	}
	return a.Store.Resolve(id, top)
}

// enclosingRepo returns the nearest directory around the working directory that holds a .git file or a .git
// directory with a HEAD, or "". Sandboxes leave empty .git directories, which git does not accept either. It
// stands in for a git that is missing, was interrupted or refuses the repo: outside a repo Resolve takes
// the only session, which in a repo may be another repo's.
func enclosingRepo() string {
	dir, err := os.Getwd()
	if err == nil {
		dir, err = filepath.EvalSymlinks(dir)
	}
	for err == nil {
		git := filepath.Join(dir, ".git")
		if info, lerr := os.Lstat(git); lerr == nil {
			_, herr := os.Lstat(filepath.Join(git, "HEAD"))
			if !info.IsDir() || !errors.Is(herr, os.ErrNotExist) {
				return dir
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func first(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

// runFlags are run's options, PROFILE and the arguments after it.
type runFlags struct {
	gauntletAgent                         string
	connectAttempts                       int
	relay                                 string // project label of the Compose relay to join
	versions                              map[string]string
	setup                                 [][]byte
	caches                                []string
	check                                 *serviceCheck
	workdir, pull, restart                string
	publish                               []string // LOCAL:REMOTE pairs with distinct local ports
	ttl                                   time.Duration
	uploads, downloads                    []transfer
	timeout                               time.Duration
	dry, autoRemove, supervise            bool
	replicas, parallel                    int
	name                                  string
	labels                                []string
	backend, host                         string
	provider                              string              // external provider name for --backend=provider
	providerOpts                          map[string][]string // parsed --provider-opt KEY=VALUE pairs
	gpu                                   string              // RunPod GPU spec, alias or auto
	gpuCount                              int                 // GPUs per RunPod pod (1-8)
	gpuCountSet                           bool                // whether --gpu-count was set on the CLI
	runpodCloud                           string              // RunPod cloud tier (secure or community)
	runpodImage                           string              // RunPod pod container image
	runpodImageExplicit                   bool                // whether image came from flag, env or config (not built-in default)
	runpodOpts                            map[string]string   // parsed --runpod-opt KEY=VALUE pairs
	message                               string              // extra instructions for a cloud agent's prompt
	rendezvous                            string              // as given; "" is tailcat
	detach, keep, noHold, noHoldSet, help bool
	profile                               string // session.Profile: "" is gauntlet
	profileLock                           string
	profileFile                           string   // local script for the custom profile
	profileName                           string   // session.ScriptName, from a manifest
	envFile                               string   // local KEY=VALUE file uploaded for gauntlet or a script profile
	env                                   []string // -e names, each set, non-empty and single-line in sortie's environment
	image                                 string   // container image a script profile runs in
	gauntlet                              []string // arguments for the profile: gauntlet flags, or a script profile's args
}

// runShortFlags are run's docker-style one-letter spellings of its long flags.
var runShortFlags = map[string]string{"w": "workdir", "p": "publish", "l": "label", "e": "env", "d": "detach", "i": "interactive", "t": "tty"}

// expandShort applies the booleans d, i and t that open a one-dash group (-dit) and returns the long
// spelling of the option after them, "" when there is none. An option takes the rest of the group as
// its value: -p80:80, -dp=80:80. It reports false for an unknown letter.
func (f *runFlags) expandShort(group string) (string, bool) {
	for group != "" {
		letter, rest := group[:1], group[1:]
		long, ok := runShortFlags[letter]
		switch {
		case !ok:
			return "", false
		case strings.HasPrefix(rest, "="):
			return "--" + long + rest, true
		case !strings.Contains("dit", letter):
			if rest != "" {
				rest = "=" + rest
			}
			return "--" + long + rest, true
		case letter == "d":
			f.detach = true
		}
		group = rest // a foreground run attaches a terminal without -i and -t
	}
	return "", true
}

func runFlagNames() []string {
	var names []string
	for _, c := range schemaCommands {
		for _, arg := range c.Args {
			if long, ok := strings.CutPrefix(arg.Name, "--"); ok && c.Name == "run" {
				names = append(names, long)
			}
		}
	}
	return names
}

// longRunOption returns the long spelling of a one-dash word that names a long option of run, as in
// -label=a=b, which every other command accepts too.
func longRunOption(arg string) (string, bool) {
	name, _, _ := strings.Cut(strings.TrimPrefix(arg, "-"), "=")
	return "-" + arg, slices.Contains(runFlagNames(), name)
}

// experimentalAgyEnabled reports whether the opt-in SORTIE_EXPERIMENTAL_AGY feature flag is set.
func experimentalAgyEnabled() (bool, error) {
	raw := strings.Trim(os.Getenv("SORTIE_EXPERIMENTAL_AGY"), " \t\r\n")
	switch strings.ToLower(raw) {
	case "", "0", "false", "off":
		return false, nil
	case "1", "true":
		return true, nil
	default:
		return false, usageErrf("SORTIE_EXPERIMENTAL_AGY expects true or false (or 1/0)")
	}
}

// checkExperimentalBackend refuses new launches or doctor checks on experimental backends unless
// their feature flag is enabled. Existing saved sessions stay readable and removable without it.
func checkExperimentalBackend(name string) error {
	if name != "agy" {
		return nil
	}
	ok, err := experimentalAgyEnabled()
	if err != nil {
		return err
	}
	if !ok {
		return usageErrf("the agy backend is experimental (Antigravity enforces strict agent-environment quotas and declines SSH setup); set SORTIE_EXPERIMENTAL_AGY=1 to opt in")
	}
	return nil
}

// parseRunFlags is parseRunOptions plus experimental-backend and profile-arg checks.
func parseRunFlags(args []string) (runFlags, error) {
	f, err := parseRunOptions(args)
	if err == nil && !f.help {
		err = checkExperimentalBackend(f.backend)
	}
	if err == nil && !f.help {
		err = checkProfileArgs(f.profile, f.gauntlet, true)
	}
	return f, err
}

// parseRunOptions parses OPTIONS PROFILE [ARGS...] (--NAME, --NAME=VALUE, --NAME VALUE, single-dash,
// short forms, help tokens; "--" ends options). PROFILE is a built-in name or script path containing
// "/"; trailing args pass verbatim. Backend names are trimmed and case-folded to canonical spelling.
func parseRunOptions(args []string) (runFlags, error) {
	var f runFlags
	var rawProviderOpts, rawRunPodOpts, setup []string
	var sawNoHold, sawHold bool
	profile, haveProfile := "", false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" || !isFlagArg(arg) {
			if arg == "--" {
				i++
			}
			if i < len(args) {
				profile, haveProfile = args[i], true
				f.gauntlet = append(f.gauntlet, args[i+1:]...)
			}
			break
		}
		if isHelpToken(arg) {
			f.help = true
			continue
		}
		if !strings.HasPrefix(arg, "--") {
			long, ok := longRunOption(arg)
			if !ok {
				long, ok = f.expandShort(arg[1:])
			}
			if !ok {
				// The argument is not echoed: it may be free-form text meant for the profile.
				raw, _, _ := strings.Cut(arg[1:], "=")
				if raw == "profile" {
					return f, usageErrf("unknown flag --profile; pass PROFILE as a positional argument (see sortie run --help)")
				}
				if near := closest(raw, runFlagNames()); near != "" && len(raw) > 2 {
					return f, usageErrf("unknown flag; did you mean --%s? (see sortie run --help)", near)
				}
				return f, usageErrf("unknown flag; options go before PROFILE (see sortie run --help)")
			}
			if long == "" {
				continue
			}
			arg = long
		}
		name := strings.TrimPrefix(arg, "--")
		name, val, hasVal := strings.Cut(name, "=")
		value := func() (string, error) {
			var v string
			if hasVal {
				v = val
			} else {
				if i+1 >= len(args) {
					return "", usageErrf("--%s needs a value", name)
				}
				i++
				v = args[i]
			}
			// Paths get the ASCII-only trim of path envs: an NBSP or BOM at either
			// end is part of the file name. In other values (tokens, text),
			// Unicode-space padding and a BOM (editor/Windows clipboard) trim like
			// ASCII space.
			if name == "env-file" || name == "setup" {
				v = strings.Trim(v, " \t\r\n")
			} else {
				v = textbound.TrimEnvToken(v)
			}
			if v == "" {
				return "", usageErrf("--%s needs a value", name)
			}
			if name == "backend" || name == "provider" {
				v = foldBackendName(v)
			}
			return v, nil
		}
		boolean := func(dst *bool) error {
			*dst = true
			if hasVal {
				var err error
				if *dst, err = strconv.ParseBool(val); err != nil {
					return usageErrf("--%s expects true or false", name)
				}
			}
			return nil
		}
		intRange := func(dst *int, lo, hi int) error {
			v, e := value()
			if e != nil {
				return e
			}
			n, e := strconv.Atoi(v)
			if e != nil || n < lo || n > hi {
				return usageErrf("--%s expects %d-%d", name, lo, hi)
			}
			*dst = n
			return nil
		}
		posDuration := func(dst *time.Duration) error {
			v, e := value()
			if e != nil {
				return e
			}
			dur, e := parseDuration(v)
			if e != nil || dur <= 0 {
				return usageErrf("--%s needs a positive duration; %s", name, durationUnits)
			}
			*dst = dur
			return nil
		}
		checkedStr := func(dst *string, ok func(string) bool, msg string) error {
			v, e := value()
			if e != nil {
				return e
			}
			if !ok(v) {
				return usageErrf("%s", msg)
			}
			*dst = v
			return nil
		}
		var err error
		switch name {
		case "workdir":
			err = checkedStr(&f.workdir, func(v string) bool { return strings.HasPrefix(v, "/") && !textbound.HasControl(v) }, "--workdir requires an absolute path")
		case "connect-attempts":
			err = intRange(&f.connectAttempts, 1, 20)
		case "restart":
			var v string
			if v, err = value(); err == nil {
				choices := []string{"no", "on-failure"}
				if !slices.Contains(choices, v) {
					err = usageErrf("--restart expects no or on-failure%s", didYouMean(v, choices))
				} else {
					f.restart = v
				}
			}
		case "supervise":
			err = boolean(&f.supervise)
		case "publish":
			v, e := value()
			if e != nil {
				return f, e
			}
			l, _, e := ports(v)
			if e != nil {
				return f, usageErrf("--publish expects LOCAL:REMOTE ports in 1-65535")
			}
			if slices.ContainsFunc(f.publish, func(p string) bool { prev, _, _ := ports(p); return prev == l }) {
				return f, usageErrf("--publish names the same local port twice")
			}
			f.publish = append(f.publish, v)
		case "pull":
			var v string
			if v, err = value(); err == nil {
				choices := []string{"always", "missing", "never"}
				if !slices.Contains(choices, v) {
					err = usageErrf("--pull expects always, missing or never%s", didYouMean(v, choices))
				} else {
					f.pull = v
				}
			}
		case "upload", "download":
			var v string
			if v, err = value(); err == nil {
				var t transfer
				t, err = transferSpec(v, name == "download")
				if name == "upload" {
					f.uploads = append(f.uploads, t)
				} else {
					f.downloads = append(f.downloads, t)
				}
			}
		case "dry-run":
			err = boolean(&f.dry)
		case "rm":
			err = boolean(&f.autoRemove)
		case "timeout":
			err = posDuration(&f.timeout)
		case "ttl":
			err = posDuration(&f.ttl)
		case "parallel":
			err = intRange(&f.parallel, 1, 32)
		case "replicas":
			err = intRange(&f.replicas, 1, 256)
		case "name":
			err = checkedStr(&f.name, session.ValidName, "invalid --name (use 1-63 letters, digits, dots, underscores or dashes, starting with a letter, excluding bc-)")
		case "label":
			var v string
			if err = checkedStr(&v, session.ValidLabel, "--label expects KEY=VALUE"); err == nil {
				f.labels = append(f.labels, v)
			}
		case "backend":
			f.backend, err = value()
		case "host":
			f.host, err = value()
		case "provider":
			f.provider, err = value()
		case "provider-opt":
			var pair string
			if pair, err = value(); err == nil {
				rawProviderOpts = append(rawProviderOpts, pair)
			}
		case "gpu":
			err = checkedStr(&f.gpu, func(v string) bool { return !textbound.HasControl(v) }, "--gpu contains invalid characters")
		case "gpu-count":
			err = intRange(&f.gpuCount, 1, 8)
			f.gpuCountSet = true
		case "runpod-cloud":
			var v string
			if v, err = value(); err == nil {
				v = strings.ToLower(v)
				choices := []string{"secure", "community"}
				if !slices.Contains(choices, v) {
					err = usageErrf("--runpod-cloud expects secure or community%s", didYouMean(v, choices))
				} else {
					f.runpodCloud = v
				}
			}
		case "runpod-image":
			err = checkedStr(&f.runpodImage, session.ValidImage, "--runpod-image: not a container image reference")
			if err == nil {
				f.runpodImageExplicit = true
			}
		case "runpod-opt":
			var pair string
			if pair, err = value(); err == nil {
				rawRunPodOpts = append(rawRunPodOpts, pair)
			}
		case "message":
			if f.message, err = value(); err == nil {
				if verr := backend.ValidateMessage(f.message); verr != nil {
					err = usageErrf("--message: %v", verr)
				}
			}
		case "rendezvous":
			var v string
			if v, err = value(); err == nil {
				choices := []string{backend.RendezvousTailcat, backend.RendezvousNtfy, backend.RendezvousGitRef, backend.RendezvousTailnet, backend.RendezvousBoot}
				if !slices.Contains(choices, v) {
					err = usageErrf("--rendezvous expects tailcat, ntfy, gitref, tailnet or boot%s", didYouMean(v, choices))
				} else {
					f.rendezvous = v
				}
			}
		case "detach":
			err = boolean(&f.detach)
		case "gauntlet-agent":
			f.gauntletAgent, err = value()
		case "env-file":
			f.envFile, err = value()
		case "setup":
			var file string
			file, err = value()
			setup = append(setup, file)
		case "env":
			var key string
			if key, err = value(); err == nil {
				err = checkEnvKey(key)
				f.env = append(f.env, key)
			}
		case "image":
			err = checkedStr(&f.image, session.ValidImage, "--image: not a container image reference")
		case "keep":
			err = boolean(&f.keep)
		case "no-hold":
			err = boolean(&f.noHold)
			sawNoHold = true
			f.noHoldSet = true
		case "hold":
			var hold bool
			err = boolean(&hold)
			f.noHold = !hold
			sawHold = true
			f.noHoldSet = true
		case "interactive", "tty":
			err = boolean(new(bool)) // accepted like -i and -t
		default:
			if name == "profile" {
				err = usageErrf("unknown flag --profile; pass PROFILE as a positional argument (see sortie run --help)")
			} else {
				// Not echoed: the name may be free-form text.
				err = usageErrf("unknown flag; options go before PROFILE (see sortie run --help)")
				if near := closest(name, runFlagNames()); near != "" && len(name) > 2 {
					err = usageErrf("unknown flag; did you mean --%s? (see sortie run --help)", near)
				}
			}
		}
		if err != nil {
			return f, err
		}
	}
	if f.help {
		return f, nil // help wins over the cross-checks below: nothing runs
	}
	if sawNoHold && sawHold {
		return f, usageErrf("--no-hold and --hold conflict")
	}
	if err := applyRunConfig(&f); err != nil {
		return f, err
	}
	switch {
	case !haveProfile:
		return f, usageErrf("run needs a PROFILE: %s, or a path to your own script (see sortie run --help)", strings.Join(launchProfiles(), ", "))
	case strings.ContainsAny(profile, "/"+string(os.PathSeparator)):
		f.profile, f.profileFile = remote.ProfileCustom, profile
	case profile == remote.ProfileGauntlet:
	case profile == remote.ProfileCustom || !remote.KnownProfile(profile):
		// Not echoed, as for flags: the token may be free-form text.
		if near := closest(profile, launchProfiles()); near != "" {
			return f, usageErrf("unknown profile; did you mean %q? (see sortie profiles)", near)
		}
		return f, usageErrf("unknown profile; use one of %s, or a path to your own script (containing /)", strings.Join(launchProfiles(), ", "))
	default:
		f.profile = profile
	}
	if err := f.configureGauntlet(); err != nil {
		return f, err
	}
	script := f.profile != "" && f.profile != remote.ProfileShell
	if f.parallel > 0 && f.replicas == 0 {
		return f, usageErrf("--parallel needs --replicas")
	}
	if f.pull != "" && f.image == "" {
		return f, usageErrf("--pull needs --image")
	}
	if f.workdir != "" && !script {
		return f, usageErrf("--workdir requires a script profile")
	}
	if f.profile == "gust" {
		f.keep = true
	}
	if f.ttl > 0 && f.keep || f.keep && f.autoRemove {
		return f, usageErrf("--keep conflicts with --ttl and --rm")
	}
	if f.restart == "on-failure" {
		if _, err := restartRetries(); err != nil {
			return f, err
		}
		if !script || !f.detach {
			return f, usageErrf("--restart=on-failure requires one detached script profile")
		}
		f.supervise = true
		f.keep = true
	}
	if f.supervise && !f.detach {
		return f, usageErrf("--supervise requires --detach")
	}
	if f.detach && f.autoRemove {
		return f, usageErrf("--rm requires a foreground workload")
	}
	if f.detach && len(f.downloads) > 0 {
		return f, usageErrf("--download requires a foreground workload")
	}
	if f.detach && (f.managed() || f.supervise) && !monitorSupported {
		return f, usageErrf("detached supervision requires Unix")
	}
	if option := f.workloadOption(); option != "" {
		if f.profile == remote.ProfileShell {
			return f, usageErrf("%s needs a workload, and the shell profile runs none; remove the session with sortie rm", option)
		}
		if f.replicas > 1 {
			return f, usageErrf("%s applies to one workload, not --replicas", option)
		}
	}
	if !script && f.image != "" {
		return f, usageErrf("--image is for script profiles, not gauntlet or shell")
	}
	if (f.profile == "docker" || f.profile == "gust") && f.image != "" {
		return f, usageErrf("the %s profile runs on the host and takes no --image", f.profile)
	}
	if f.profile == remote.ProfileShell && (f.envFile != "" || len(f.env) != 0) {
		return f, usageErrf("--env-file and -e are for gauntlet and script profiles, not shell")
	}
	if f.host != "" && f.backend != "ssh" {
		return f, usageErrf("--host is for the ssh backend only")
	}
	if (sawNoHold || sawHold) && f.backend != "grok" {
		if sawHold {
			return f, usageErrf("--hold is for the grok backend only")
		}
		return f, usageErrf("--no-hold is for the grok backend only")
	}
	if f.provider != "" && f.backend != "provider" {
		return f, usageErrf("--provider is for the provider backend only")
	}
	if len(rawProviderOpts) > 0 && f.backend != "provider" {
		return f, usageErrf("--provider-opt is for the provider backend only")
	}
	if len(rawProviderOpts) > 0 {
		var perr error
		if f.providerOpts, perr = backend.ParseProviderOpts(rawProviderOpts); perr != nil {
			return f, usageErrf("%s", perr.Error())
		}
	}
	if f.gpu != "" && f.backend != "runpod" {
		return f, usageErrf("--gpu is for the runpod backend only")
	}
	if f.gpuCountSet && f.backend != "runpod" {
		return f, usageErrf("--gpu-count is for the runpod backend only")
	}
	if f.runpodCloud != "" && f.backend != "runpod" {
		return f, usageErrf("--runpod-cloud is for the runpod backend only")
	}
	if f.runpodImage != "" && f.backend != "runpod" {
		return f, usageErrf("--runpod-image is for the runpod backend only")
	}
	if len(rawRunPodOpts) > 0 && f.backend != "runpod" {
		return f, usageErrf("--runpod-opt is for the runpod backend only")
	}
	if len(rawRunPodOpts) > 0 {
		var rerr error
		if f.runpodOpts, rerr = backend.ParseRunPodOpts(rawRunPodOpts); rerr != nil {
			return f, usageErrf("%s", rerr.Error())
		}
	}
	if f.message != "" && (f.backend == "ssh" || f.backend == "provider" || f.backend == "runpod") {
		return f, usageErrf("--message is for cloud backends; the %s backend has no agent to read it", f.backend)
	}
	if f.rendezvous != "" && (f.backend == "ssh" || f.backend == "provider" || f.backend == "runpod") {
		return f, usageErrf("--rendezvous is for cloud backends; the %s backend reports its address directly", f.backend)
	}
	if (f.rendezvous == backend.RendezvousTailnet || f.rendezvous == backend.RendezvousBoot) && f.backend == "agy" {
		return f, usageErrf("--rendezvous=%s requires Grok; use tailcat, ntfy or gitref with agy", f.rendezvous)
	}
	return f, f.loadSetup(setup)
}

// workloadOption names an option in f that follows one workload, or returns "".
func (f runFlags) workloadOption() string {
	switch {
	case f.autoRemove:
		return "--rm"
	case f.timeout > 0:
		return "--timeout"
	case f.ttl > 0:
		return "--ttl"
	case len(f.publish) > 0:
		return "--publish"
	case len(f.downloads) > 0:
		return "--download"
	case f.restart == "on-failure": // it sets supervise
		return "--restart=on-failure"
	case f.supervise:
		return "--supervise"
	}
	return ""
}

// foldBackendName canonicalizes backend names via NFC + cases.Fold (no NFKC,
// so fullwidth tokens stay unknown).
func foldBackendName(s string) string {
	// ASCII fast path, identical to the general path (on ASCII, NFC is identity
	// and Fold lower-cases): skips Fold's per-call caser allocation.
	ascii := true
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return strings.ToLower(s)
	}
	return cases.Fold().String(norm.NFC.String(s))
}

func (f runFlags) options() map[string]string {
	opts := map[string]string{
		"host":         f.host,
		"provider":     f.provider,
		"gpu":          f.gpu,
		"runpod_cloud": f.runpodCloud,
	}
	if f.gpuCount > 0 {
		opts["gpu_count"] = strconv.Itoa(f.gpuCount)
	}
	if f.runpodImage != "" && (f.runpodOpts["template"] == "" || f.runpodImageExplicit) {
		opts["runpod_image"] = f.runpodImage
	}
	if enc, err := backend.EncodeProviderOpts(f.providerOpts); err == nil && enc != "" {
		opts["provider_opts"] = enc
	}
	if enc, err := backend.EncodeRunPodOpts(f.runpodOpts); err == nil && enc != "" {
		opts["runpod_opts"] = enc
	}
	return opts
}

// backendFor rebuilds a session's backend from what the session recorded.
func backendFor(s *session.Session) (backend.Backend, error) {
	opts := map[string]string{}
	if s.Provider != "" {
		opts["provider"] = s.Provider
	}
	if s.Transport == session.TransportSSH {
		host := s.Addr
		if s.User != "" {
			host = s.User + "@" + host
		}
		opts["host"] = host
	}
	return backend.New(s.Backend, opts)
}

// sessionDirPath gives the remote session directory in ~/... form.
func sessionDirPath(s *session.Session) string {
	return strings.ReplaceAll(remote.SessionDir, "{id}", s.ID)
}

// qSessionDir is sessionDirPath quoted for the remote login shell: IDs come from session state
// and never reach a remote command unquoted. vm.UploadCtx paths stay raw: it quotes them.
func qSessionDir(s *session.Session) string { return remote.Path(sessionDirPath(s)) }

// tmuxTarget names the run's tmux session exactly (=), quoted because zsh expands a leading = and the
// remote login shell may be zsh.
func tmuxTarget(s *session.Session) string { return remote.Quote("=sortie-" + s.ID) }

// cacheDir holds verified release downloads and the list of tailcat relays. XDG_CACHE_HOME is a path env (ASCII
// trim only, like XDG_STATE_HOME/SORTIE_SSH_KEY: a leading Unicode space is a real
// path character) handled here, not by os.UserCacheDir: blank counts as unset (as
// in DefaultStore), while UserCacheDir errors on a padded or blank value as relative.
func cacheDir() (string, error) {
	if d := strings.Trim(os.Getenv("XDG_CACHE_HOME"), " \t\r\n"); d != "" {
		if !filepath.IsAbs(d) {
			return "", fmt.Errorf("path in $XDG_CACHE_HOME is relative")
		}
		return filepath.Join(d, "sortie"), nil
	}
	if _, set := os.LookupEnv("XDG_CACHE_HOME"); set {
		// Blank: os.UserCacheDir would call it relative, so use the platform
		// default. textbound.HomeDir rejects an empty home, which would yield a
		// cwd-relative ".cache/sortie".
		home, err := textbound.HomeDir()
		if err != nil {
			return "", err
		}
		switch runtime.GOOS {
		case "darwin":
			return filepath.Join(home, "Library", "Caches", "sortie"), nil
		case "windows":
			if d := strings.Trim(os.Getenv("LocalAppData"), " \t\r\n"); d != "" && filepath.IsAbs(d) {
				return filepath.Join(d, "sortie"), nil
			}
		}
		return filepath.Join(home, ".cache", "sortie"), nil
	}
	d, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(d) {
		if runtime.GOOS == "windows" {
			home, herr := textbound.HomeDir()
			if herr != nil {
				return "", herr
			}
			if filepath.IsAbs(home) {
				return filepath.Join(home, ".cache", "sortie"), nil
			}
		}
		return "", fmt.Errorf("cache directory is relative")
	}
	return filepath.Join(d, "sortie"), nil
}

func (a *App) step(format string, args ...any) {
	text := fmt.Sprintf(format, args...)
	if a.target != "" {
		text = a.target + ": " + text
	}
	// args carry operator/network text (tags, workdirs): an embedded newline or
	// escape must not forge a log line or repaint the terminal.
	a.writeErrLocked(fmt.Sprintf("%s\n", "==> "+textbound.SingleLine(textbound.RedactHome(text))))
}
