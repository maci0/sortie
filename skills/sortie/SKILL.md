---
name: sortie
description: Launch remote workloads, run commands, transfer files, inspect sessions, manage fleets, and collect results on cloud VMs, RunPod GPUs, or SSH hosts via Sortie CLI.
---

# Sortie CLI

Commands below omit the `sortie` prefix where unambiguous.

## Discovery and JSON mode

- Help: `sortie --help`, `sortie COMMAND --help`, `sortie help TYPE NAME` (`profile`|`backend`|`rendezvous`).
- Offline spec (no creds): `sortie schema [COMMAND]` (clispec JSON: args, defaults, enums, output fields, error kinds, exit codes).
- Put `-o json` **before** command: `sortie -o json ls`, `sortie -o json run -d --keep shell`. Errors emit JSON on stderr.
- Capture session ID (or `--name NAME` / `-l k=v`) and pass `ID`/`NAME` explicitly; never rely on implicit selection.

## Non-interactive rules

- `sortie run` needs TTY and attaches by default: pass `-d`/`--detach` or managed wait flag (`--rm`, `--timeout`, `--ttl`, `--download`).
- Use `sortie exec ID -- CMD...` (forwards remote exit status), not interactive `ssh`, without TTY.
- Non-blocking reads: `logs --follow=false --tail N`, `events --follow=false`, `stats --no-stream`.
- Prefer `sortie -o json inspect ID` over `status` (returns OS/CPU/RAM/disk + `gpu`, `gpu_count`, `cost_per_hour`; never resumes idle Grok).

## Launch and lifecycle

- Preflight: `sortie -o json doctor --backend=grok --profile=shell` (or `--backend=runpod`, `--all`). Preview: `sortie run --dry-run [OPTIONS] PROFILE [ARGS...]`.
- Options **before** `PROFILE`; trailing args go verbatim to profile.
- Backends: default `grok` (cloud VM), `--backend=runpod` (direct TCP SSH, `/exec`-pinned host key, needs `RUNPOD_API_KEY`), `--backend=ssh --host=user@host`, `--backend=provider --provider=NAME`. Avoid `agy` (experimental `SORTIE_EXPERIMENTAL_AGY=1`, quota-limited).
- Pass `--keep` to retain cloud VMs post-exit (needed for later `exec`/`cp`/`sync`/artifacts).
- RunPod:
  - Rank GPUs: `sortie -o json gpus [--cloud all|secure|community] [--count N] [--min-vram GB] [--max-price USD] [--available] [--workload balanced|llm|training|vram] [--sort value|price|vram|vram-per-dollar|tflops-per-dollar|bw-per-dollar] [--limit N]` (`/v2/catalog/gpus` with `RUNPOD_API_KEY`, else keyless public GraphQL).
  - Launch flags: `--gpu=SPEC|auto|best-value|cheapest|best-vram`, `--gpu-count=1..8`, `--runpod-cloud=secure|community`, `--runpod-image=REF`, repeatable `--runpod-opt=KEY=VALUE` (`disk`, `volume`, `datacenter`, `min-vram`, `max-price`, `workload`, `sort`, `cuda`, `template`, `network-volume`). Defaults: `SORTIE_RUNPOD_{GPU,GPU_COUNT,CLOUD,IMAGE}` / `config.yaml` (`gpu`, `gpu_count`, `runpod_cloud`, `runpod_image`) / Compose (`runpod_opt`).
  - `pause ID` stops pod (halts GPU billing, keeps disk, closes budget interval); `resume ID` starts, refreshes IP/port/host key, reopens budget interval; `rm ID` saves final usage to `events/` and deletes pod (`DELETE /v2/pods/{id}`).
- Grok hold vs `--no-hold`:
  - Default hold keeps agent turn open so VM stays awake without local process.
  - `--no-hold` (`SORTIE_NO_HOLD=1` / `config.yaml` `no_hold: true`) ends turn once SSH is up (0 hold tokens). Idle VMs suspend after ~10-15m unless `sortie service install` (background service for all no-hold sessions, or `service install ID...`) or `sortie keepalive --no-turn ID...` runs on an online host; `ssh`/`exec`/`cp`/`sync` auto-wake suspended Grok VMs once.
  - `pause ID...` switches hold→`--no-hold` (VM stays up); `resume ID...` reopens hold turn.
  - The VM's GitHub login expires after ~1 h without a new turn. Before HTTPS `git`/`gh` on it: `sortie git-login ID...`, or `sortie exec --git-login ID -- CMD`. To renew by itself: `sortie service install --git-login` or `keepalive --no-turn --git-login`. Free while the login works, else one short agent turn; refused while the agent is in a turn.
- State: `machine: running` = active/available (incl. idle-turn Grok); `machine: stopped` = archived/cancelled/expired/stopped. `run` = `running`, `exited N`, or `disabled` (`shell`).

## Cost, files, fleets, and cleanup

- Cost/budgets: `sortie -o json budget` (UTC-day hours, `estimated_usd`, `burn_rate_usd_per_hour`, `by_backend`; caps: `--daily-hours`, `--daily-usd`, `--max-active`). `sortie -o json usage [--watch] [ID | --all]` (RunPod `/v2/billing/pods` USD spend or live estimate, GPU/disk split, balance; Grok token overhead).
- Transfer: `sortie cp [-r] [--resume] SRC DST` (`ID:remote`), `sortie sync ID LOCAL REMOTE`.
- Collect before `rm`: `artifacts ls/pull`, `export ID DEST`, `pull ID`/`diff ID` (gauntlet), `logs --follow=false ID`.
- Fleets: `run -d --keep --replicas N --parallel P --name base -l k=v PROFILE`; `batch -l k=v --parallel P exec -- CMD...` (flags before `exec`); `compose` (`init`, `config`, `up`, `ps`, `logs`, `scale`, `watch`, `rolling-update`, `down`); `mux start` (SSH multiplexing).
- Preview destructive ops: `--dry-run`; apply: `--yes` (`prune`, `batch rm`, `compose down`, `reconcile`).
- `rm ID` permanently deletes Grok VM/conversation or RunPod pod + deploy keys; `-f` forces removal of cloud `shell`, unreachable machines, or unpushed git work.

## Secrets and diagnostics

- Secrets only via `--env-file PATH` (mode 600, SSH upload) or `-e NAME` (local env; `-e NAME=VALUE` refused). Never in `--message`, `--runpod-opt`, `--provider-opt`, `--label`, `--name`, or profile args.
- Diagnostics: `health ID`, `logs --saved ID` (survives `rm`), `journal ID`, `recover --scan`/`recover ID`, `usage ID`.
- Refresh skill post-upgrade: `sortie skill install --force [DIRECTORY]`.
