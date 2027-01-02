<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.svg">
    <img src="docs/assets/logo-light.svg" alt="sortie" width="330">
  </picture>
</h1>

Remote workload runner over SSH. [Backends](docs/backend/README.md): Grok, RunPod GPU pods, SSH, external providers, experimental Antigravity (`SORTIE_EXPERIMENTAL_AGY=1`). [Rendezvous](docs/rendezvous/README.md) discovers cloud VM addresses; [profiles](docs/profiles/README.md) run [Gauntlet](https://github.com/maci0/gauntlet), Paseo Bun, cluster workers, GitHub Actions, Blender, benchmarks, shells, or custom scripts.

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

Hosts: Linux/macOS (amd64/arm64). Workers: Linux x86_64. Windows: CI cross-compile/vet, plus a run of `sortie service`; `update` refused (upgrade via `go install`). Finish/`rm` pre-rename launcher sessions with that launcher (separate store).

Install from `main` (Go bin dir on `PATH`):

```sh
go install github.com/maci0/sortie/cmd/sortie@main
sortie --help
```

Checkout install (e.g., if published binary lacks `sortie skill install`): `go install ./cmd/sortie` from repo root.

### Check your backend

All backends need an SSH key. Cloud VMs default to unencrypted `~/.ssh/id_ed25519`; `ssh`/`provider`/`runpod` also accept ssh-agent. Overrides: `SORTIE_SSH_KEY`, `SSH_AUTH_SOCK`.

- **[SSH server](docs/backend/ssh.md)**: authorize pubkey, verify host key in `~/.ssh/known_hosts`, check worker prerequisites.
- **[RunPod](docs/backend/runpod.md)**: set `RUNPOD_API_KEY`; rank GPUs via `sortie gpus` (works keyless via public GraphQL); run `sortie doctor --backend=runpod --profile=shell`.
- **[Grok](docs/backend/grok.md) / [Gauntlet](docs/profiles/gauntlet.md)**: clean pushed GitHub branch. Gauntlet also needs `GH_TOKEN`/`GITHUB_TOKEN` (or signed-in `gh`), `~/.microagent/config.toml` (`MICROAGENT_CONFIG`), and `git config user.name`/`user.email`. `sortie usage` needs `CURSOR_API_KEY`. Check defaults: `sortie doctor`.

### Try an SSH session

Replace `user@worker` with your SSH target; use an unused session name. Preflight and dry-run:

```sh
sortie doctor --backend=ssh --host=user@worker --profile=shell
sortie run --dry-run --backend=ssh --host=user@worker -d --name first shell
```

Launch detached, check, run a command, preview and remove:

```sh
sortie run --backend=ssh --host=user@worker -d --name first shell
sortie health first
sortie ssh first -- hostname
sortie rm --dry-run first
sortie rm first                      # takes several IDs or names
```

`rm` leaves the SSH server running. Other workloads: `sortie profiles`, `sortie help profile NAME`. Collect outputs before `rm`.

### Save a project in sortie.yaml

Single runs: `sortie run`. Repeatable/multi-service projects: run `sortie compose init` in the project directory, pick a profile and backend, and preview with `sortie config` (or `sortie compose --file Sortiefile config` for `Sortiefile`). See [Compose guide](docs/fleet/README.md#compose).

### Open the dashboard (optional)

`sortie manager` (Linux/macOS, Git, [Bun](https://bun.sh)) fetches latest [Sortie Manager](https://github.com/maci0/sortie-manager) GitHub release, caches source+locked deps by tag, verifies exact Bun version. Opens browser or prints private login link (keep private). Ctrl-C stops; `SORTIE_MANAGER_PORT` overrides 7777.

### Install the agent skill (optional)

Offline bundled [Sortie skill](skills/sortie/SKILL.md) (non-interactive rules, JSON/schema, Grok/RunPod lifecycle, GPUs, budgets, fleets, diagnostics):

```sh
sortie skill install
```

Writes `~/.agents/skills/sortie/SKILL.md` and prints path. Per-project: `sortie skill install .agents/skills` from root. Identical reinstall is safe; local edits preserved unless `--force` (`-f`).

## Usage

[Commands](#commands) · [Run options](#run-options) · [Selection and recovery](#selection-and-recovery) · [Scripting](#scripting) · [Profiles](#profiles) · [Backends](#backends)

### Commands

See [CLI reference](docs/cli.md), [examples](examples/README.md), [reproducible workers](docs/fleet/environments.md), [Nomad jobs](docs/nomad/README.md), [supervision](docs/sessions/supervision.md).

```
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
sortie timeline [--since DUR] [ID]   draw when sessions launched, ran and ended
sortie events [--follow=false] [ID]  follow local lifecycle events
sortie audit [OPTIONS] [ID]          list the sortie commands run here, by whom and their result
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
sortie libvirt [--ui]                show and control sessions in virt-manager and virsh
sortie screenshot [ID] FILE          save the current VNC frame as a PNG file
sortie rename ID NAME                change a local session name
sortie resume [ID...]                resume cloud agent turns or start stopped RunPod pods
sortie pause [ID...]                 end Grok turns (zero-token keepalive) or stop RunPod pods
sortie keepalive [OPTIONS] ID...     keep cloud agents active until interrupted
sortie service install|uninstall|status|run
                                     keep --no-hold Grok VMs awake in the background
sortie git-login [ID...]             renew the GitHub login of Grok VMs if it has expired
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

Options go before `PROFILE`; trailing args pass verbatim (invalid built-in args fail pre-launch).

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
--gauntlet-agent=NAME  microagent (default) or agy (Gemini Neon, worker login, one loop)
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
                     $SORTIE_NO_HOLD or config.yaml no_hold; needs sortie service, a running
                     keepalive --no-turn or auto-wake)
--hold               Grok only: keep the agent hold turn even when $SORTIE_NO_HOLD or config.yaml sets no_hold
--message=TEXT       extra instructions for a cloud agent (no secrets: it is part of the prompt)
--rendezvous=NAME    how a cloud VM reports its address: boot (default on Grok), tailcat (default on Antigravity), ntfy, gitref or tailnet (Grok only); see docs/rendezvous/README.md
-h, --help           show help
```

Startup cap (preflight→readiness): 15m (`shell`), 1h (other profiles); replicas cap preflight and each machine separately; earlier deadlines apply; +2m rollback on failure; attached/workload lifetimes uncapped.

Use `sortie profiles` (required/paired env), `sortie ps` (IDs), `sortie -o json inspect ID` (never resumes idle Grok; `status` may). See [fleet workflows](docs/fleet/README.md). `sortie logs` follows from start by default (`-f`/`--follow`, `--follow=false` snapshot, `--tail N` default `all`, e.g. `sortie logs --tail 1 --follow=false ID`).

ID defaults to newest session for current repo, or sole session outside a repo. `exec`/`ssh` require `--` before command (`sortie exec -- COMMAND`). State dir: `$XDG_STATE_HOME/sortie` (default `~/.local/state/sortie`); `rm` saves ≤256 MiB log at `logs/ID.log`. Exit codes: 0 ok, 1 error, 2 usage, 3 `update --check` available, 124 `wait --timeout`, 130 interrupted; `wait`/`exec`/`ssh` forward remote exit code.

Examples: `sortie inspect --format '{{.Machine}}' ID`, `sortie ps --format '{{.ID}} {{.Profile}}'`, `sortie events --follow=false`, `sortie system orphans`. See [local state](docs/sessions/local-state.md) before import/recovery.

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

`ps`/`ls`/`list`: `-a`/`--all` (default true), `-q`/`--quiet` (IDs), repeatable `-f`/`--filter` (backend/name/profile/label/status), `--sort` (created/name/backend/profile), `--watch`. `batch`: repeatable `-l`/`--label` (all match), `--parallel`, `--dry-run`, `-y`/`--yes`. `compose`: same with `-f`/`--file` instead of `--label`, plus `--template`, `-d`/`--detach` (`up`). Place options before/after action, except `batch exec` (before) and `compose init`/`watch`-specific options (after). Durations accept `30m`, `12h`, `7d`. See `sortie COMMAND --help`.

### Scripting

`-o json` before command emits one JSON doc (JSONL for `events`, streaming `stats`, `usage`, `ps --watch`); errors emit `{"error":{"kind":...,"message":...}}` as stderr's last line. Text mode prints empty listings to stderr only. Color/bold are TTY-only (`NO_COLOR` disables). `sortie schema` emits [clispec](https://clispec.dev) 0.3 offline without credentials.

```sh
sortie -o json run -d shell   # prints {"id":…,"backend":…,"profile":…}
sortie -o json ls | jq -r '.items[].id'
sortie schema status
```

## Profiles

See [profile guide](docs/profiles/README.md) or `sortie help profile NAME`. Custom scripts use their path as profile.

| Profile | Runs | Configuration |
| --- | --- | --- |
| [`gauntlet`](docs/profiles/gauntlet.md) | clones branch, runs Gauntlet with args | launcher microagent config + GitHub access; optional worker env file |
| [`shell`](docs/profiles/shell.md) | idle shell (`sortie ssh ID`) | none |
| [`docker`](docs/profiles/docker.md) | local Docker Engine + readiness | root or passwordless sudo; `--keep` on cloud VMs |
| [`gust`](docs/profiles/gust.md) | prepares a Gust compile worker | Linux x86-64, `gust-` session name, root or passwordless sudo to install packages |
| [`buildkit`](docs/profiles/buildkit.md) | one BuildKit build in disposable container | Docker + build context |
| [`devcontainer`](docs/profiles/devcontainer.md) | opens configured workspace | Dev Container CLI + Docker |
| [`jupyter`](docs/profiles/jupyter.md) | JupyterLab on loopback | JupyterLab + `JUPYTER_TOKEN` |
| [`ollama`](docs/profiles/ollama.md) | local inference server | Ollama + model files |
| [`vllm`](docs/profiles/vllm.md) | model serving on loopback | vLLM, compatible hardware, `VLLM_MODEL` |
| [`ray`](docs/profiles/ray.md) | Python job in local netns | Ray + Linux namespaces |
| [`redis`](docs/profiles/redis.md) | temporary Redis service | redis-server |
| [`postgres`](docs/profiles/postgres.md) | private PostgreSQL cluster | PostgreSQL tools + `POSTGRES_PASSWORD` |
| [`relay`](docs/profiles/relay.md) | WireGuard hub or Tailscale peer relay between machines that cannot reach each other | Linux with a public UDP port, such as an [EC2 instance](docs/backend/ec2.md) |
| [`playwright`](docs/profiles/playwright.md) | browser server on loopback | Playwright + matching browsers |
| [`code-server`](docs/profiles/code-server.md) | browser editor on loopback | code-server + `PASSWORD` |
| [`k0s`](docs/profiles/k0s.md) | k0s worker joining controller | `K0S_TOKEN`; opt `NODE_IP`, `NODE_NAME`, `NODE_LABELS`, `NODE_TAINTS` |
| [`paseo`](docs/profiles/paseo.md) | latest stable maci0/paseo-bun daemon (Linux x86_64, loopback) | opt `PASEO_PORT` (6767) |
| [`nomad`](docs/profiles/nomad.md) | Nomad client (on-demand/external server; trusted private RPC) | Tailscale/`SORTIE_NOMAD_IP` locally, or `NOMAD_SERVERS` in worker env; opt `NOMAD_DATACENTER`, `NOMAD_NODE_CLASS`, `NOMAD_NETWORK_INTERFACE`, `NODE_NAME` |
| [`ghrunner`](docs/profiles/ghrunner.md) | GitHub Actions runner (ephemeral default) in rootless Podman (unprivileged) | `GH_RUNNER_URL`, `GH_RUNNER_TOKEN`; opt `GH_RUNNER_LABELS`, `GH_RUNNER_EPHEMERAL=0` |
| [`blender`](docs/profiles/blender.md) | inclusive animation frame range → numbered PNGs | none |
| [`geekbench`](docs/profiles/geekbench.md) | Geekbench 6 CPU → one JSON line | opt `GEEKBENCH_LICENSE_EMAIL` + `GEEKBENCH_KEY` together (unlicensed uploads publicly) |
| [`bench`](docs/profiles/bench.md) | CPU/mem/disk/HTTPS [benchmark](docs/labs/vm-benchmarks.md) → one JSON line | opt `GEEKBENCH=6`; opt `GEEKBENCH_LICENSE_EMAIL` + `GEEKBENCH_KEY` together (unlicensed Geekbench uploads publicly) |
| [Custom script](docs/profiles/custom.md) | uploads/runs local script (`PROFILE` contains `/`) | opt `NAME=VALUE` pairs |

Script profiles run in tmux (`sortie logs ID`, `sortie wait ID`). Env file (`--env-file` + `-e NAME` from your environment) uploads over SSH; required keys checked pre-provision. `--image=REF` runs script in Docker (`--privileged --network host`).

## Backends

See [backend guide](docs/backend/README.md), `sortie help backend ssh`, `sortie doctor --backend=ssh --host=user@server --profile=shell`. Capacity varies by account/date.

| Backend | Needs | Observed capacity |
| --- | --- | --- |
| [`grok`](docs/backend/grok.md) | `grok login` | ≥**905 concurrent VMs** (Ultra, cap unknown); earlier tests reached 31 (SuperGrok), 10 (Premium) ([measurements](docs/labs/vm-benchmarks.md#grok-ultra-concurrency)) |
| [`agy`](docs/backend/agy.md) *(experimental)* | `SORTIE_EXPERIMENTAL_AGY=1`, Antigravity login, local tmux | 15-env quota (`RESOURCE_EXHAUSTED`); agent refuses tailcat SSH setup |
| [`ssh`](docs/backend/ssh.md) | server, host key in `~/.ssh/known_hosts`, bash, git, tmux, curl, sha256sum/shasum | host-dependent |
| [`provider`](docs/backend/provider.md) | `sortie-provider-<NAME>` on `PATH` (`provision`/`status`/`release` → direct TCP SSH) | provider-dependent |
| [`runpod`](docs/backend/runpod.md) | `RUNPOD_API_KEY`, SSH key/agent; direct TCP SSH (`/exec`-pinned host key) | account/region GPU availability (`sortie gpus`) |

A detached cloud workload requests release on exit unless `--keep`, `--timeout`, `--publish` or `--restart=on-failure` is set; detaching alone does not keep the VM. Kept VMs stay until `sortie rm` or `--ttl`. `shell` has no exit marker (explicit `rm`). [Foreground cleanup/transfers](docs/fleet/README.md#transfers-and-cleanup) follow options; copy files out before forced `rm`. [Grok](docs/backend/grok.md) · [RunPod](docs/backend/runpod.md) · [Antigravity](docs/backend/agy.md)

## Rendezvous

Cloud VMs report tailcat addresses via [rendezvous](docs/rendezvous/README.md): default [boot](docs/rendezvous/boot.md) on Grok (Grok env starts SSH before agent acts, falling back to agent) and [tailcat](docs/rendezvous/tailcat.md) on Antigravity (both report directly over SSH relays); [ntfy](docs/rendezvous/ntfy.md) (rate-limits/bans busy IPs); [gitref](docs/rendezvous/gitref.md) (private GitHub repo required for any cloud profile); [tailnet](docs/rendezvous/tailnet.md) (Grok runtime config + MagicDNS). SSH, providers, RunPod supply endpoints directly.

## Status

- **Verified:** Gauntlet on Grok/SSH; attach/logs/pull/rm/update; local tests: Paseo Bun + cache reuse, managed Nomad server+client, manager submission, alloc stats, idle shutdown; Docker Engine + `hello-world` on Grok ([VM capabilities](docs/labs/vm-benchmarks.md#grok-linux-vm-capabilities)); k0s join/reset (2 VMs) and unlicensed Geekbench on Grok ([lab](docs/labs/address-discovery-and-profile-e2e.md)).
- **Experimental / unverified:** `agy`; cloud Nomad join, cloud `--image`, Geekbench licensing.

## Docs

- [Watch manifests](docs/fleet/watch.md) · [Lock scripts](docs/fleet/locks.md) · [Rolling updates](docs/fleet/rolling.md) · [Budgets](docs/fleet/budget.md)
- [Resource stats](docs/sessions/stats.md) · [Session timeline](docs/sessions/README.md#timeline) · [Audit log](docs/sessions/audit.md) · [libvirt/screenshots](docs/sessions/libvirt.md) · [Resumable copy](docs/sessions/copy.md) · [Journal recovery](docs/sessions/journal.md)
- [SSH troubleshooting](docs/setup/troubleshooting.md) · [Support bundle](docs/sessions/diagnose.md) · [Docs index](docs/README.md) · [Changelog](CHANGELOG.md) · [Security](SECURITY.md)

Inspect untrusted checkouts with [sortie-git-safe.sh](scripts/sortie-git-safe.sh).

## Developing

Run `make reference` after schema changes (tests check [docs/cli.md](docs/cli.md) drift). `make check` runs the full gate (Go, shellcheck, git, Python 3.10+); see [CONTRIBUTING.md](CONTRIBUTING.md).

## License

AGPL-3.0.
