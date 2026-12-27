---
name: sortie
description: Use the Sortie CLI to launch remote workloads, run commands, transfer files, inspect sessions, manage fleets, and collect results on cloud VMs, RunPod GPUs, or SSH hosts.
---

# Sortie CLI

## Discovery and JSON mode

- Help: `sortie --help`, `sortie COMMAND --help`, `sortie help TYPE NAME` (`profile`, `backend`, `rendezvous`).
- Machine-readable spec (offline, no credentials): `sortie schema [COMMAND]` (clispec JSON: args, defaults, enums, output fields, error kinds, exit codes).
- Put `-o json` **before** the command: `sortie -o json ls`, `sortie -o json run -d --keep shell`. Errors emit JSON on stderr.
- Always capture the session ID (or pass `--name NAME` / `-l key=value`) and pass `ID`/`NAME` explicitly; never rely on implicit default selection in automation.

## Non-interactive rules

- `sortie run` requires a TTY and attaches by default: pass `-d` (`--detach`) or a managed wait flag (`--rm`, `--timeout`, `--ttl`, `--download`).
- Use `sortie exec ID -- CMD...` (exits with remote status), not interactive `ssh`, without a TTY.
- Avoid blocking streams unless intended: use `logs --follow=false --tail N`, `events --follow=false`, and `stats --no-stream`.
- Prefer `sortie -o json inspect ID` over `status` for read-only checks (`inspect` returns OS/CPU/RAM/disk inventory plus `gpu`, `gpu_count`, `cost_per_hour`, and never resumes an idle Grok agent).

## Launch and lifecycle

- Preflight: `sortie -o json doctor --backend=grok --profile=shell` (or `--backend=runpod`, `--all`). Preview without provisioning: `sortie run --dry-run [OPTIONS] PROFILE [ARGS...]`.
- Options go **before** `PROFILE`; trailing args go verbatim to the profile.
- Backends: default `grok` (cloud VM), `--backend=runpod` (RunPod GPU pods over direct TCP SSH with `/exec`-pinned host key; needs `RUNPOD_API_KEY`), `--backend=ssh --host=user@host`, or `--backend=provider --provider=NAME`. Avoid `agy` (experimental via `SORTIE_EXPERIMENTAL_AGY=1`, quota-limited).
- Pass `--keep` to retain cloud VMs after a script exits (required for later `exec`, `cp`, `sync`, or artifact collection).
- RunPod GPU selection and lifecycle:
  - Rank GPUs before launch: `sortie -o json gpus [--cloud all|secure|community] [--count N] [--min-vram GB] [--max-price USD] [--available] [--workload balanced|llm|training|vram] [--sort value|price|vram|vram-per-dollar|tflops-per-dollar|bw-per-dollar] [--limit N]` (uses `/v2/catalog/gpus` with `RUNPOD_API_KEY`, or public GraphQL with no key).
  - RunPod launch flags: `--gpu=SPEC|auto|best-value|cheapest|best-vram`, `--gpu-count=1..8`, `--runpod-cloud=secure|community`, `--runpod-image=REF`, repeatable `--runpod-opt=KEY=VALUE` (`disk`, `volume`, `datacenter`, `min-vram`, `max-price`, `workload`, `sort`, `cuda`, `template`, `network-volume`). Env/config defaults: `SORTIE_RUNPOD_{GPU,GPU_COUNT,CLOUD,IMAGE}` / `config.yaml` (`gpu`, `gpu_count`, `runpod_cloud`, `runpod_image`) / Compose (`runpod_opt`).
  - `sortie pause ID` stops a RunPod pod (halts GPU compute billing, keeps disk, closes budget interval); `sortie resume ID` starts it, refreshes dynamic IP/port and host key, and reopens the budget interval; `sortie rm ID` saves final usage to `events/` and deletes the pod (`DELETE /v2/pods/{id}`).
- Grok hold vs zero-token `--no-hold`:
  - Default hold mode keeps a Grok agent turn open so the VM stays awake without a local process.
  - `--no-hold` (or `SORTIE_NO_HOLD=1` / `config.yaml` `no_hold: true`) ends the turn once SSH is up (0 hold tokens). Idle VMs suspend after ~10-15 min unless `sortie keepalive --no-turn ID...` runs on an online host; `ssh`/`exec`/`cp`/`sync` auto-wake suspended Grok VMs once.
  - `sortie pause ID...` switches active hold sessions to `--no-hold` without stopping the VM; `sortie resume ID...` reopens a hold turn.
- State semantics: `machine: running` means the VM/pod is active/available (including idle-turn Grok VMs); `machine: stopped` means archived, cancelled, expired, or stopped. `run` is the profile state (`running`, `exited N`, or `disabled` for `shell`).

## Cost, files, fleets, and cleanup

- Cost and budgets: `sortie -o json budget` reports UTC-day hours, `estimated_usd`, `burn_rate_usd_per_hour`, and `by_backend`; enforce launch caps with `--daily-hours`, `--daily-usd`, `--max-active`. `sortie -o json usage [--watch] [ID | --all]` reports RunPod exact `/v2/billing/pods` USD spend (or live uptime estimate), GPU/disk split, and balance, or Grok token overhead.
- Transfer: `sortie cp [-r] [--resume] SRC DST` (`ID:remote`) and `sortie sync ID LOCAL REMOTE`.
- Collect before `rm`: `sortie artifacts ls/pull`, `sortie export ID DEST`, `sortie pull ID` / `sortie diff ID` (gauntlet), or `sortie logs --follow=false ID`.
- Fleets: `sortie run -d --keep --replicas N --parallel P --name base -l key=val PROFILE`, `sortie batch -l key=val --parallel P exec -- CMD...` (flags before `exec`), or `sortie compose` (`init`, `config`, `up`, `ps`, `logs`, `scale`, `watch`, `rolling-update`, `down`). Use `sortie mux start` for SSH multiplexing.
- Preview destructive ops with `--dry-run`; apply with `--yes` (`prune`, `batch rm`, `compose down`, `reconcile`).
- `sortie rm ID` permanently deletes the Grok VM/conversation or RunPod pod and deploy keys; pass `-f` to force-remove cloud `shell` sessions, unreachable machines, or unpushed git work.

## Secrets and diagnostics

- Pass secrets only via `--env-file PATH` (mode 600, uploaded over SSH) or `-e NAME` (from local env; `-e NAME=VALUE` is refused). Never put secrets in `--message`, `--runpod-opt`, `--provider-opt`, `--label`, `--name`, or profile args.
- Diagnostics: `sortie health ID`, `sortie logs --saved ID` (survives `rm`), `sortie journal ID`, `sortie recover --scan` / `sortie recover ID`, `sortie usage ID`.
- Refresh installed skill after upgrades: `sortie skill install --force [DIRECTORY]`.
