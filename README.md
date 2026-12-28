<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.svg">
    <img src="docs/assets/logo-light.svg" alt="sortie" width="330">
  </picture>
</h1>

Sortie runs workloads on remote machines over SSH. Choose a [backend](docs/backend/README.md) to launch a machine on Grok, RunPod GPU pods, your SSH server, an external provider, or experimental Antigravity (`SORTIE_EXPERIMENTAL_AGY=1`). Select a [rendezvous](docs/rendezvous/README.md) for cloud address discovery and a [profile](docs/profiles/README.md) for [Gauntlet](https://github.com/maci0/gauntlet), Paseo Bun, cluster workers, GitHub Actions, Blender, benchmarks, shells or custom scripts.

![Sortie selects a backend, launches a profile on a machine and inspects the session over SSH.](docs/assets/diagrams/overview.svg)

[Project page](https://maci0.github.io/sortie/) · [Quickstart](#getting-started) · [Sortiefile and sortie.yaml](#save-a-project-in-sortieyaml) · [Documentation](docs/README.md) · [Agent skill](skills/sortie/SKILL.md) · [Backend contexts](docs/setup/README.md) · [Fleet operations](docs/fleet/README.md) · [Diagnostics](docs/setup/diagnostics.md)

```sh
sortie run shell                      # a fresh VM, your terminal attached to it
sortie run gauntlet review -r project # gauntlet reviews this repo's branch on a VM
sortie run -d -e K0S_TOKEN k0s        # a k0s worker, its join token from your environment
sortie ls                             # what is running where
sortie rm --dry-run ID                # preview cleanup of a specific session
```

## Getting started

### Install

Run Sortie on Linux or macOS (amd64/arm64) with Linux x86_64 workers. CI only cross-compiles and vets Windows, where `update` is refused; upgrade there via `go install`.

Finish or `rm` any pre-rename launcher sessions with that launcher first; it uses a separate store.

With Go installed and its bin dir on `PATH`, install from `main`:

```sh
go install github.com/maci0/sortie/cmd/sortie@main
sortie --help
```

To install this checkout instead (e.g. if the published binary lacks `sortie skill install`), run `go install ./cmd/sortie` from the repo root.

### Check your backend

Every backend needs an SSH key. Cloud VMs default to an unencrypted `~/.ssh/id_ed25519`. The `ssh`, `provider`, and `runpod` backends also accept ssh-agent keys. Override paths with `SORTIE_SSH_KEY` and `SSH_AUTH_SOCK`.

- **Existing [SSH server](docs/backend/ssh.md)**: authorize your public key, verify the server key in `~/.ssh/known_hosts` and check the linked worker prerequisites.
- **[RunPod](docs/backend/runpod.md)**: set `RUNPOD_API_KEY`, compare GPU bang-for-the-buck with `sortie gpus` (works without a key via public GraphQL), and run `sortie doctor --backend=runpod --profile=shell`.
- **[Grok](docs/backend/grok.md) or [Gauntlet](docs/profiles/gauntlet.md)**: use a clean, pushed GitHub branch. Gauntlet also needs a GitHub token (`GH_TOKEN`, `GITHUB_TOKEN` or a signed-in `gh`), `~/.microagent/config.toml` (override with `MICROAGENT_CONFIG`), and Git identity (`git config user.name` and `user.email`). `sortie usage` also needs a user API key in `CURSOR_API_KEY`. Run `sortie doctor` to check the defaults.

### Try an SSH session

Replace `user@worker` with your SSH login and a real hostname or IP. Use an unused session name. Check the host and preview the launch first:

```sh
sortie doctor --backend=ssh --host=user@worker --profile=shell
sortie run --dry-run --backend=ssh --host=user@worker -d --name first shell
```

Start the detached shell session, run a command, then preview and confirm cleanup:

```sh
sortie run --backend=ssh --host=user@worker -d --name first shell
sortie health first
sortie ssh first -- hostname
sortie rm --dry-run first
sortie rm first                      # takes several IDs or names
```

Removal leaves the SSH server running. For other workloads, run `sortie profiles` and `sortie help profile NAME`. Collect outputs before removal.

### Save a project in sortie.yaml

Use `sortie run` for single launches. To repeat a launch or manage multiple services, run `sortie compose init` in the project directory, pick a profile and backend, and preview `sortie.yaml` with `sortie config`.

For `Sortiefile`, pass it explicitly (`sortie compose --file Sortiefile config`). See the [Compose guide](docs/fleet/README.md#compose) for YAML fields, launch, downloads and cleanup.

### Open the dashboard (optional)

Run `sortie manager` on Linux or macOS with Git and [Bun](https://bun.sh). Sortie fetches the latest [Sortie Manager](https://github.com/maci0/sortie-manager) release from GitHub, caches source and locked dependencies by tag, and checks its exact Bun version.

Your browser opens when ready; otherwise open the printed private login link (keep it private). Press Ctrl-C to stop. `SORTIE_MANAGER_PORT` overrides default port 7777.

### Install the agent skill (optional)

Install the bundled [Sortie skill](skills/sortie/SKILL.md) offline; it covers non-interactive usage, JSON/schema discovery, Grok and RunPod lifecycle options, GPU discovery, cost budgets, fleets, and diagnostics.

```sh
sortie skill install
```

Writes `~/.agents/skills/sortie/SKILL.md` and prints its path. For one project, run `sortie skill install .agents/skills` from its root. Reinstalling an identical file is safe; local edits are preserved unless `--force` (`-f`) is given to refresh an outdated or modified copy.

## Usage

[Commands](#commands) · [Run options](#run-options) · [Selection and recovery](#selection-and-recovery) · [Scripting](#scripting) · [Profiles](#profiles) · [Backends](#backends)

### Commands

See the [generated command reference](docs/cli.md), [example manifests](examples/README.md), [reproducible workers](docs/fleet/environments.md), [Nomad jobs](docs/nomad/README.md) and [supervisor setup](docs/sessions/supervision.md).

```
RUN AND FOLLOW
sortie run [OPTIONS] PROFILE [ARGS...]
                                     start a machine, run a profile, attach (see run --help)
sortie ls|list|ps [OPTIONS]          list sessions, machine state and installed versions
sortie attach [ID]                   reattach to the run (detach: Ctrl-b d)
sortie logs [OPTIONS] [ID]           show or follow the run log
sortie wait [OPTIONS] [ID]           block until the profile exits; exit with its status
sortie exec [-it] ID|-- COMMAND...
                                     run one command on the machine, exit with its status
sortie ssh [ID|--] [COMMAND...]      shell, or one command, on the machine
sortie start|stop|restart [ID...]    control workloads on their existing machines
sortie rm [-f] [--dry-run] [ID... | AGENT... | --all]
                                     stop the run, release the machine, delete its deploy key
sortie profiles                      list built-in profiles and environment keys

INSPECT
sortie status [ID]                   show machine and profile state (may resume Grok)
sortie inspect [OPTIONS] [ID]        read state and resource inventory without resuming
sortie health [ID]                   check profile readiness
sortie top [ID]                      list processes by CPU use
sortie stats [OPTIONS] [ID | --all]  sample resources or use --watch for a dashboard
sortie usage [--watch] [ID | --all]  show Grok token/cache use or RunPod USD spend and balance
sortie gpus [OPTIONS]                rank RunPod GPUs by value score, price, VRAM/$, TFLOPS/$ and GB/s/$
sortie snapshot [ID]                 show recorded environment versions
sortie history [--since DUR] [ID]    list recorded lifecycle events
sortie events [--follow=false] [ID]  follow local lifecycle events
sortie journal [ID]                  inspect local operation records
sortie journal --no-resource ID      state that an interrupted launch left no machine
sortie diagnose [ID]                 write a private support bundle

FILES AND GIT
sortie cp [-r|--resume] SOURCE DEST  copy files between this host and a session
sortie sync ID LOCAL REMOTE          upload changed files incrementally
sortie artifacts ls [ID] | pull ID DEST
                                     list or collect script artifacts
sortie export ID DEST                download the artifacts directory
sortie archive save|ls|prune         save, list or prune local artifacts
sortie cache-save ID [REMOTE...]     save build caches for another run
sortie pull [ID]                     fetch a gauntlet run's commits and uncommitted work (sortie-ID/wip)
sortie diff [ID]                     show tracked changes since Gauntlet launched

MACHINES
sortie port [ID] LOCAL:REMOTE        forward a loopback port through SSH
sortie mux start|status|stop         run or inspect the local SSH connection multiplexer
sortie libvirt                       show and control sessions in virt-manager and virsh
sortie screenshot [ID] FILE          save the current VNC frame as a PNG file
sortie rename ID NAME                change a local session name
sortie resume [ID...]                resume cloud agent turns or start stopped RunPod pods
sortie pause [ID...]                 end Grok turns (zero-token keepalive) or stop RunPod pods
sortie keepalive [OPTIONS] ID...     keep cloud agents active until interrupted
sortie prune [--dry-run | --yes]     preview or forget archived, cancelled or expired Grok sessions, delete their deploy keys
sortie recover --scan | ID           find untracked Grok agents, finish an interrupted launch or save a run log
sortie session export|import|recover export, import or recover sessions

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
sortie budget [OPTIONS]              report machine hours, USD spend and burn rate or set launch limits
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
```

### Run options

Put options before `PROFILE`. Sortie passes everything after `PROFILE` to the profile verbatim. It refuses arguments that a built-in profile does not take before starting a machine.

```
PROFILE              see sortie profiles for built-ins and required environment keys.
                     shell opens a shell, the rest run a script. Or a path containing / to
                     your own script (needs a #! line), like cloud-init user data
--name=NAME          unique session name, usable wherever a live ID is accepted
-l, --label=KEY=VALUE
                     repeatable metadata for selection (never put secrets in labels)
--upload=LOCAL:REMOTE
                     copy an input file or directory before launch (repeatable)
--setup=FILE         run a local Bash script on the machine after uploads and before PROFILE
                     (repeatable, in order; failure ends the launch)
--download=REMOTE:LOCAL
                     wait for completion and copy results, keeping the machine by default (repeatable, new paths only)
-w, --workdir=PATH   absolute working directory for a script or container
--pull=POLICY        Docker image pull policy (always, missing, never)
--connect-attempts=N initial SSH attempts, 1-20 (default 5)
--restart=POLICY     no (default) or on-failure for a detached script
--supervise          monitor one detached workload locally (Unix)
-p, --publish=LOCAL:REMOTE
                     forward a local loopback port to a remote one while waiting
                     (repeatable, distinct local ports)
--timeout=DUR        stop a workload after DUR, keeping the session until any --ttl
--ttl=DUR            request safe cleanup at completion or lifetime limit
--rm                 request safe removal after a foreground workload finishes
--dry-run            preview the launch without contacting a provider
--replicas=N         launch 1-256 sessions; more than one needs --detach
--parallel=N         concurrent replica launches (1-32, default 4), needs --replicas
--backend=NAME       agy, grok, provider, runpod, ssh (agy is experimental: set SORTIE_EXPERIMENTAL_AGY=1)
                     (default: $SORTIE_BACKEND, else the config.yaml context, else grok)
--host=[USER@]HOST[:PORT]
                     server for the ssh backend; its host key must be in ~/.ssh/known_hosts
                     (default: $SORTIE_HOST, else the config.yaml context)
--provider=NAME      external provider for the provider backend; runs sortie-provider-<NAME>
                     on PATH (default: $SORTIE_PROVIDER, else the config.yaml context)
--provider-opt=KEY=VALUE
                     provider option passed to provision (repeatable, provider backend only)
--gpu=SPEC           RunPod GPU model or selector: auto (default), best-value, cheapest, best-vram,
                     or GPU ID/alias (default: $SORTIE_RUNPOD_GPU, else config.yaml context)
--gpu-count=N        RunPod GPUs per pod, 1-8 (default: $SORTIE_RUNPOD_GPU_COUNT, else config.yaml, else 1)
--runpod-cloud=TIER  RunPod cloud tier: secure or community (default: $SORTIE_RUNPOD_CLOUD, else config.yaml)
--runpod-image=REF   RunPod container image (default: $SORTIE_RUNPOD_IMAGE, else config.yaml,
                     else runpod/pytorch:1.0.2-cu1281-torch280-ubuntu2404)
--runpod-opt=KEY=VALUE
                     RunPod pod option (repeatable: disk, volume, datacenter, min-vram, min-vcpu,
                     min-ram, max-price, workload, sort, cuda, template, network-volume)
--env-file=PATH      NAME=VALUE lines exported to gauntlet or a script profile; uploaded over SSH (mode 600)
-e, --env=NAME       add NAME with its value from sortie's environment to the env file
                     (repeatable; wins over an --env-file line); NAME=VALUE is refused
--image=REF          run the script profile in this container image (privileged, host network)
-d, --detach         start the run, print its ID and do not attach
-i, --interactive, -t, --tty
                     accepted for docker run compatibility; a foreground run attaches a terminal
--keep               keep a cloud VM alive after the profile exits; --timeout, --publish, --download and
                     --restart=on-failure do the same, unless --ttl or --rm removes the session
--no-hold            Grok only: end the agent turn once SSH is up (zero hold tokens; default from
                     $SORTIE_NO_HOLD or config.yaml no_hold; needs running keepalive --no-turn or auto-wake)
--hold               Grok only: keep the agent hold turn even when $SORTIE_NO_HOLD or config.yaml sets no_hold
--message=TEXT       extra instructions for a cloud agent (no secrets: it is part of the prompt)
--rendezvous=NAME    how a cloud VM reports its address: boot (default on Grok), tailcat (default on Antigravity), ntfy, gitref or tailnet (Grok only); see docs/rendezvous/README.md
-h, --help           show help
```

Single-machine startup (preflight through readiness) is capped at 15 minutes for `shell` and 1 hour for other profiles; replicas get separate limits per preflight and per machine start. Earlier deadlines still apply. Failed launches get 2 extra minutes for rollback. Startup limits do not apply to attached sessions or workload lifetimes.

Run `sortie profiles` for required/paired env keys, `sortie ps` for IDs, and `sortie -o json inspect ID` for machine/profile state (`status` may resume an idle Grok agent; `inspect` never does). See [fleet workflows](docs/fleet/README.md) for Compose, transfers, recovery and telemetry.

`sortie logs` follows from the start by default; use `-f`/`--follow` explicitly, `--follow=false` for a snapshot, and `--tail N` for the last N lines (default `all`), e.g. `sortie logs --tail 1 --follow=false ID` for a benchmark's final line.

ID defaults to the newest session for the current repo, or the sole session outside a repo. `exec` and `ssh` require `--` before a command (`sortie exec -- COMMAND`). Sessions live in `$XDG_STATE_HOME/sortie` (default `~/.local/state/sortie`); `rm` keeps up to the last 256 MiB of each run log at `logs/ID.log`. Exit codes: 0 success, 1 error, 2 usage, 3 update available (`update --check`), 124 `wait --timeout`, 130 interrupted; `wait`, `exec` and `ssh` forward the remote exit code.

Examples: `sortie inspect --format '{{.Machine}}' ID` (one field), `sortie ps --format '{{.ID}} {{.Profile}}'` (one line per session), `sortie events --follow=false` (finite stream), `sortie system orphans` (untracked artifacts). Read [local state](docs/sessions/local-state.md) before importing or recovering sessions.

### Selection and recovery

```sh
sortie run --name render -l role=worker -d --keep bench
sortie ps -a --sort name --filter label=role=worker
sortie ps -q -f backend=grok
sortie ps --watch
sortie wait --timeout 30m --interval 10s render
sortie logs --follow=false --tail 1 render
sortie rm --dry-run render
sortie logs --saved 20261212-120000
```

`ps`/`ls`/`list` accept `-a, --all` (default true), `-q, --quiet` (IDs only), repeatable `-f, --filter` (backend, name, profile, label, status), `--sort` (created, name, backend, profile), and `--watch`. `batch` takes repeatable `-l, --label` (all must match), `--parallel`, `--dry-run`, and `-y, --yes`. `compose` takes those same options with `-f, --file` instead of `--label`, plus `--template`, and `-d, --detach` for `up`. Options go before or after the action, except `batch exec` requires them before, and options specific to `compose init`/`compose watch` go after. Durations accept units like `30m`, `12h`, `7d`. See `sortie COMMAND --help` for examples.

### Scripting

With `-o json` before the command, data commands emit one JSON document (JSON Lines for `events`, streaming `stats`, `usage`, `ps --watch`); errors print `{"error":{"kind":...,"message":...}}` as stderr's last line. In text mode, empty listings print to stderr and nothing to stdout. Color and bold appear only on a terminal; set `NO_COLOR` to turn them off. `sortie schema` emits [clispec](https://clispec.dev) 0.3 specs (commands, args, output fields, error kinds, exit codes) offline without credentials.

```sh
sortie -o json run -d shell   # prints {"id":…,"backend":…,"profile":…}
sortie -o json ls | jq -r '.items[].id'
sortie schema status
```

## Profiles

See the [profile guide](docs/profiles/README.md) for prerequisites, argument order, outputs and cleanup. Use `sortie help profile NAME` for a built-in profile. Custom scripts use their path as the profile.

| Profile | Runs | Configuration |
| --- | --- | --- |
| [`gauntlet`](docs/profiles/gauntlet.md) | clones your branch and runs Gauntlet with the supplied arguments | microagent config and GitHub access on the launcher, optional worker env file |
| [`shell`](docs/profiles/shell.md) | nothing; reconnect with `sortie ssh ID` | none |
| [`docker`](docs/profiles/docker.md) | starts a local Docker Engine and checks readiness | root or passwordless sudo; use `--keep` on cloud VMs |
| [`buildkit`](docs/profiles/buildkit.md) | one BuildKit build in a disposable container | Docker and a build context |
| [`devcontainer`](docs/profiles/devcontainer.md) | opens a configured workspace | Dev Container CLI and Docker |
| [`jupyter`](docs/profiles/jupyter.md) | JupyterLab on loopback | JupyterLab and `JUPYTER_TOKEN` |
| [`ollama`](docs/profiles/ollama.md) | local inference server | Ollama and model files |
| [`vllm`](docs/profiles/vllm.md) | model serving on loopback | vLLM, compatible hardware and `VLLM_MODEL` |
| [`ray`](docs/profiles/ray.md) | Python job in a local network namespace | Ray and Linux namespaces |
| [`redis`](docs/profiles/redis.md) | temporary Redis service | redis-server |
| [`postgres`](docs/profiles/postgres.md) | private PostgreSQL cluster | PostgreSQL tools and `POSTGRES_PASSWORD` |
| [`playwright`](docs/profiles/playwright.md) | browser server on loopback | Playwright and matching browser binaries |
| [`code-server`](docs/profiles/code-server.md) | browser editor on loopback | code-server and `PASSWORD` |
| [`k0s`](docs/profiles/k0s.md) | k0s worker joining an existing controller | `K0S_TOKEN`; optional `NODE_IP`, `NODE_NAME`, `NODE_LABELS`, `NODE_TAINTS` |
| [`paseo`](docs/profiles/paseo.md) | Latest stable maci0/paseo-bun daemon on Linux x86_64, loopback only | Optional `PASEO_PORT` (6767) |
| [`nomad`](docs/profiles/nomad.md) | Nomad client with an on-demand or external server. Use trusted private RPC. | Tailscale or `SORTIE_NOMAD_IP` locally, or `NOMAD_SERVERS` in the worker env file. Optional `NOMAD_DATACENTER`, `NOMAD_NODE_CLASS`, `NOMAD_NETWORK_INTERFACE`, `NODE_NAME` |
| [`ghrunner`](docs/profiles/ghrunner.md) | a GitHub Actions runner (ephemeral by default) in a rootless Podman container, as an unprivileged user | `GH_RUNNER_URL`, `GH_RUNNER_TOKEN` (registration token); optional `GH_RUNNER_LABELS`, `GH_RUNNER_EPHEMERAL=0` |
| [`blender`](docs/profiles/blender.md) | renders an inclusive animation frame range to numbered PNGs | none |
| [`geekbench`](docs/profiles/geekbench.md) | Geekbench 6 CPU only, ending with one JSON result line | optional `GEEKBENCH_LICENSE_EMAIL` and `GEEKBENCH_KEY` together; unlicensed runs upload publicly |
| [`bench`](docs/profiles/bench.md) | the CPU, memory, disk and HTTPS benchmark from [VM benchmarks](docs/labs/vm-benchmarks.md), ending with one JSON line | optional `GEEKBENCH=6`, plus `GEEKBENCH_LICENSE_EMAIL` and `GEEKBENCH_KEY` together; unlicensed Geekbench uploads its results publicly |
| [Custom script](docs/profiles/custom.md) | uploads and executes a local script given as PROFILE, a path containing `/` | optional `NAME=VALUE` pairs |

Script profiles run in tmux. Use `sortie logs ID` for output and `sortie wait ID` for the exit status. Sortie uploads the env file (`--env-file` lines plus each `-e NAME` from your environment) over SSH and checks required keys before provisioning. With `--image=REF`, Docker runs the script in privileged mode with host networking.

## Backends

The [backend guide](docs/backend/README.md) compares prerequisites and removal behavior. Try `sortie help backend ssh` or `sortie doctor --backend=ssh --host=user@server --profile=shell`. Recorded capacity varies by account and date.

| Backend | Needs | Observed capacity |
| --- | --- | --- |
| [`grok`](docs/backend/grok.md) | `grok login` | At least **905 concurrent VMs** on Ultra, cap unknown. Earlier tests reached 31 VMs on SuperGrok and 10 on Premium. [Measurements](docs/labs/vm-benchmarks.md#grok-ultra-concurrency) |
| [`agy`](docs/backend/agy.md) *(experimental)* | `SORTIE_EXPERIMENTAL_AGY=1`, Antigravity login, and local tmux | Strict agent-environment quotas (15 environments, `RESOURCE_EXHAUSTED`); agent refuses tailcat SSH setup |
| [`ssh`](docs/backend/ssh.md) | your server, its host key in `~/.ssh/known_hosts`; bash, git, tmux, curl, sha256sum or shasum | host-dependent |
| [`provider`](docs/backend/provider.md) | `sortie-provider-<NAME>` on `PATH` returning a direct TCP SSH endpoint (`provision`/`status`/`release`) | provider-dependent |
| [`runpod`](docs/backend/runpod.md) | `RUNPOD_API_KEY` and SSH file key or agent; direct TCP SSH with `/exec`-pinned host key | account & region GPU availability (`sortie gpus`) |

A detached cloud workload requests release on exit unless `--keep`, `--timeout`, `--publish` or `--restart=on-failure` is set; detaching alone does not keep the VM. Kept VMs stay until `sortie rm` or `--ttl`. Shell sessions have no exit marker and require explicit removal. [Foreground cleanup and transfers](docs/fleet/README.md#transfers-and-cleanup) follow selected options; copy out needed files before forced removal. [Grok keepalive and conversation deletion](docs/backend/grok.md) · [RunPod billing and pause/resume](docs/backend/runpod.md) · [Antigravity session cleanup](docs/backend/agy.md)

## Rendezvous

Grok and Antigravity need a channel to return the VM’s tailcat address. Default is [boot](docs/rendezvous/boot.md) on Grok (the repo's Grok environment starts SSH before the agent acts, falling back to the agent on failure) and [tailcat](docs/rendezvous/tailcat.md) on Antigravity; both report directly to the launcher over the SSH relays. [ntfy](docs/rendezvous/ntfy.md) rate-limits and bans busy IPs. [Git ref](docs/rendezvous/gitref.md) requires a private GitHub repo for any cloud profile. [Tailnet](docs/rendezvous/tailnet.md) requires Grok runtime config and MagicDNS. SSH, external providers, and RunPod supply the endpoint directly. [Compare trust and setup](docs/rendezvous/README.md).

## Status

Verified: Gauntlet on Grok and your own SSH server, plus attach, logs, pull, rm and self-update. Antigravity is gated behind `SORTIE_EXPERIMENTAL_AGY=1` because Antigravity enforces strict agent-environment quotas and its agent refuses SSH setup, leaving VMs unreachable by Sortie.

Local tests covered Paseo Bun startup and cache reuse, a managed Nomad server with a separate client, manager submission, allocation statistics and idle shutdown. The Docker profile installed Docker Engine on Grok and ran `hello-world`. [Grok VM capabilities](docs/labs/vm-benchmarks.md#grok-linux-vm-capabilities)

The [profile lab](docs/labs/address-discovery-and-profile-e2e.md) verified a k0s worker join and reset on two VMs and an unlicensed Geekbench run on Grok. A cloud join through the built-in Nomad profile, cloud runs with `--image` and Geekbench licensing remain unverified.

## Docs

- [Create a manifest and watch source files](docs/fleet/watch.md), [lock profile scripts](docs/fleet/locks.md), [roll out replacements](docs/fleet/rolling.md) and [limit machine hours and USD spend](docs/fleet/budget.md).
- [Watch resource use](docs/sessions/stats.md), [open sessions in virt-manager or save a screenshot](docs/sessions/libvirt.md), [resume copies](docs/sessions/copy.md) and [recover interrupted operations](docs/sessions/journal.md).
- [Troubleshoot an SSH session](docs/setup/troubleshooting.md) or [create a private support bundle](docs/sessions/diagnose.md).

[Documentation index](docs/README.md) · [Changelog](CHANGELOG.md) · [Security](SECURITY.md)

Inspect an untrusted checkout with [sortie-git-safe.sh](scripts/sortie-git-safe.sh) instead of plain git.

## Developing

Run `make reference` after schema changes. The test suite checks [docs/cli.md](docs/cli.md) for drift.

`make check` runs the full gate; it needs Go, shellcheck, git, and Python 3.10+. See [CONTRIBUTING.md](CONTRIBUTING.md).

## License

AGPL-3.0.
