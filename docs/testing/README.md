# Local SSH end-to-end tests

Also: [providers](provider.md), [Nomad](nomad.md), [service profiles](services.md), [login startup](login.md). Run from checkout:

```sh
scripts/e2e/ssh.sh
```

Prereqs: Linux, cached Go toolchain/deps, Bash, tmux, GNU tar, coreutils, procps. Offline build (`-mod=readonly`). Filter: `-run '^TestLocalSSH$/^transfer_interruptions$'`.

Harness: repo SSH test daemon on ephemeral loopback port, generated keypair, pinned host key, isolated temp homes, private tmux socket, TCP relay injecting drops/outages (no SSH account/agent/daemon/firewall changes). Real SSH exec/transfers as local user (no interactive PTYs/cloud providers).

Cases:
- Interrupted upload/download leaves dest unpublished; retry publishes exact bytes.
- 3 concurrent SSH launches + label-scoped parallel batch `rm` keep unlabelled session reachable.
- Interrupted provisioning rolls back local/remote state; fresh launch succeeds post-recovery.
- Interrupted log salvage in `rm` keeps prior saved logs + remote data; retry saves full log + removes session.
- `rm` fails safely during SSH outage, succeeds once restored.
- Compose runs Bash setup scripts in order, retries failing health probe until passing in guest `workdir` before `compose up` returns.
- `SORTIE_RESTART_RETRIES=2`: failing detached workload runs 1+2 retries, clears supervisor plan, reports final exit via `wait`.
- `sync`: new tree, same-size change, 0 files unchanged; keeps unchanged mtimes + guest-only files.
- Detached runs return before their 8s deadlines: TTL removes session; timeout stops workload, keeps for `wait`/`rm`.

## Address report over public relays

```sh
scripts/e2e/rendezvous.sh
```

Runs bootstrap + boot-terminal locally on Linux as a VM would; reports via public tailcat relays and SSHs in (no cloud VM; needs outbound HTTPS to `tailcat.dev`/relays; downloads pinned tailcat).

## virt-manager latency

```sh
go build -o .scratch/sortie-new ./cmd/sortie
scripts/e2e/virt_manager.py .scratch/sortie-old .scratch/sortie-new
```

Drives real virt-manager on hidden display (console typing + desktop changes) vs local sshd + delayed VNC; compares binaries in alternating runs. Flags: `--machines`, `--rtt`, `--runs`, `--saved` (prior readings), `--shots DIR` (saves each page). Needs Linux, virt-manager 5, sshd, Xvnc, Xvfb, `dbus-run-session`, idle host. See [results](../labs/virt-manager-latency.md).

## Live matrix

`scripts/e2e/live.py` on Linux (Python 3.10+, built Sortie) + JSON case array; dry-run default (no Sortie/state).

```json
[
  {"name":"ssh-smoke","backend":"ssh","host":"tester@disposable-host","profile":"./scripts/e2e/smoke.sh"},
  {"name":"provider-smoke","backend":"provider","provider":"lab","profile":"./scripts/e2e/smoke.sh"},
  {"name":"grok-tailcat","backend":"grok","profile":"bench"},
  {"name":"grok-gitref","backend":"grok","rendezvous":"gitref","profile":"./scripts/e2e/smoke.sh"},
  {"name":"grok-tailnet","backend":"grok","rendezvous":"tailnet","profile":"./scripts/e2e/smoke.sh"},
  {"name":"agy-tailcat","backend":"agy","profile":"./scripts/e2e/smoke.sh"}
]
```

```sh
scripts/e2e/live.py matrix.json --max-cases 6 --case-seconds 600 --total-seconds 4320

audit=$(mktemp -d)
scripts/e2e/live.py matrix.json --max-cases 6 --case-seconds 600 --total-seconds 4320 \
  --execute --sortie ./sortie --artifacts "$audit/run"
```

Use disposable targets; run from intended repo/workdir. Custom profiles need shebang + local path (`./scripts/e2e/smoke.sh`). Fields: `backend`, `profile`, `host` (SSH), `provider` (`PATH`) + optional non-secret `provider_options` (`KEY=VALUE` array). Cloud default: `tailcat` ([Rendezvous](../rendezvous/README.md) for `gitref`/`tailnet`, [Profiles](../profiles/README.md) for prereqs).

Optional `args`, `env_file` (secrets; `args`/`check` on argv). Passes on `sortie wait` exit 0 or `check` via `sortie exec ID -- …` (poll long-lived workloads; shell requires `check`, e.g. `["true"]`):

```json
{"name":"ssh-shell","backend":"ssh","host":"tester@disposable-host","profile":"shell","check":["true"]}
```

Cloud shells need `--allow-cloud-shell` (`rm --force`); others use normal `rm` (may refuse uncollected Gauntlet changes). Use disposable repos/clusters; budget for charges/side effects.

### Budgets and recovery

- Defaults: 1 worker, ≤4 cases, fail-fast (incl. failed cleanup), 900s/case + 120s cleanup, 4,200s total (`--max-cases`, `--case-seconds`, `--cleanup-seconds`, `--total-seconds`; over-budget plans rejected upfront). Timeouts: SIGINT -> SIGKILL after ≤5s grace within budget.
- Fresh state dir/case under `--artifacts` (private: logs + recovery state); launches `--keep`. On success/fail/SIGINT/SIGTERM, removes exact recorded IDs (incl. pre-failure), retrying once within cleanup budget.
- Process/provider failures (pre-ID crash or lost access) may leave billed resources: inspect state, `XDG_STATE_HOME=/path/to/run/CASE/state sortie rm ID`, see [Recovery](../recovery.md) for missing IDs/unreachable resources.

Offline verification w/ fake Sortie:

```sh
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s scripts/e2e -p '*_test.py'
```

[Documentation](../README.md) · [Managed Nomad integration test](nomad.md)
