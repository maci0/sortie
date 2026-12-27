---
name: sortie
description: Use the Sortie CLI to launch remote workloads, run commands, transfer files, inspect sessions, manage fleets, and collect results on cloud VMs or SSH hosts.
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
- Prefer `sortie -o json inspect ID` over `status` for read-only checks (`inspect` returns OS/CPU/RAM/disk inventory and never resumes an idle Grok agent).

## Launch and lifecycle

- Preflight: `sortie -o json doctor --backend=grok --profile=shell` (or `--all`). Preview without provisioning: `sortie run --dry-run [OPTIONS] PROFILE [ARGS...]`.
- Options go **before** `PROFILE`; trailing args go verbatim to the profile.
- Default backend: `grok` (cloud VM). Use `--backend=ssh --host=user@host` for your server or `--backend=provider --provider=NAME` for external providers. Avoid `agy` (experimental via `SORTIE_EXPERIMENTAL_AGY=1`, quota-limited).
- Pass `--keep` to retain cloud VMs after a script exits (required for later `exec`, `cp`, `sync`, or artifact collection).
- Grok hold vs zero-token `--no-hold`:
  - Default hold mode keeps a Grok agent turn open so the VM stays awake without a local process.
  - `--no-hold` (or `SORTIE_NO_HOLD=1` / `config.yaml` `no_hold: true`) ends the turn once SSH is up (0 hold tokens). Idle VMs suspend after ~10-15 min unless `sortie keepalive --no-turn ID...` runs on an online host; `ssh`/`exec`/`cp`/`sync` auto-wake suspended Grok VMs once.
  - `sortie pause ID...` switches active hold sessions to `--no-hold` without stopping the VM; `sortie resume ID...` reopens a hold turn.
- State semantics: `machine: running` means the VM is active/available (including idle-turn Grok VMs); `machine: stopped` means archived, cancelled, or expired. `run` is the profile state (`running`, `exited N`, or `disabled` for `shell`).

## Files, fleets, and cleanup

- Transfer: `sortie cp [-r] [--resume] SRC DST` (`ID:remote`) and `sortie sync ID LOCAL REMOTE`.
- Collect before `rm`: `sortie artifacts ls/pull`, `sortie export ID DEST`, `sortie pull ID` / `sortie diff ID` (gauntlet), or `sortie logs --follow=false ID`.
- Fleets: `sortie run -d --keep --replicas N --parallel P --name base -l key=val PROFILE`, `sortie batch -l key=val --parallel P exec -- CMD...` (flags before `exec`), or `sortie compose` (`init`, `config`, `up`, `ps`, `logs`, `scale`, `watch`, `rolling-update`, `down`). Use `sortie mux start` for SSH multiplexing.
- Preview destructive ops with `--dry-run`; apply with `--yes` (`prune`, `batch rm`, `compose down`, `reconcile`).
- `sortie rm ID` permanently deletes the Grok VM/conversation and deploy keys; pass `-f` to force-remove cloud `shell` sessions, unreachable VMs, or unpushed git work.

## Secrets and diagnostics

- Pass secrets only via `--env-file PATH` (mode 600, uploaded over SSH) or `-e NAME` (from local env; `-e NAME=VALUE` is refused). Never put secrets in `--message`, `--label`, `--name`, or profile args.
- Diagnostics: `sortie health ID`, `sortie logs --saved ID` (survives `rm`), `sortie journal ID`, `sortie recover --scan` / `sortie recover ID`, `sortie usage ID`.
- Refresh installed skill after upgrades: `sortie skill install --force [DIRECTORY]`.
