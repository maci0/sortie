# Local SSH end-to-end tests

Related checks cover [providers](provider.md), [Nomad](nomad.md), [service profiles](services.md) and [login startup](login.md).

Run from the checkout.

```sh
scripts/e2e/ssh.sh
```

Requires Linux with cached Go toolchain/deps, Bash, tmux, GNU tar, coreutils, and procps. Builds the CLI offline (`-mod=readonly`). Filter one case with e.g. `-run '^TestLocalSSH$/^transfer_interruptions$'`.

Each case runs the repo's SSH test daemon on an ephemeral loopback port with a generated key pair, pinned host key, isolated temp homes, private tmux socket, and a TCP relay that injects transfer drops/outages — no SSH account, agent, system daemon, or firewall changes needed. Runs real SSH exec/transfers as the local user (excludes interactive PTYs and cloud providers).

Cases verify:

- Interrupted uploads/downloads leave destinations unpublished; retries publish exact bytes.
- Three concurrent SSH launches + label-scoped parallel batch `rm` leave an unlabelled session reachable.
- Interrupted provisioning rolls back local/remote state; fresh launch succeeds after recovery.
- Interrupted log salvage during `rm` preserves prior saved logs and remote data; retry saves full log and removes session.
- `rm` fails safely during SSH outage and succeeds once connectivity returns.
- Compose runs Bash setup scripts in order, then retries a failing health probe until passing in guest `workdir` before `compose up` returns.
- `SORTIE_RESTART_RETRIES=2` runs a failing detached workload once plus two retries, clears the supervisor plan, and reports final exit status via `wait`.
- `sync` uploads a new tree, same-size change, then 0 files unchanged, preserving unchanged mtimes and guest-only files.
- Detached runs return before 8s deadlines: TTL removes the session; timeout stops the workload and keeps it for `wait`/`rm`.

## Address report over public relays

```sh
scripts/e2e/rendezvous.sh
```

Runs bootstrap and boot-terminal scripts locally on Linux as a VM would, reporting over public tailcat relays and logging in over SSH (no cloud VM; needs outbound HTTPS to `tailcat.dev`/relays and downloads pinned tailcat).

## virt-manager latency

```sh
go build -o .scratch/sortie-new ./cmd/sortie
scripts/e2e/virt_manager.py .scratch/sortie-old .scratch/sortie-new
```

Clicks through the real virt-manager on a hidden display, types into its console and changes the desktop,
against machines simulated by a local sshd and VNC server with a delay, and compares the given binaries in
alternating runs. `--machines`, `--rtt` and `--runs` set the scale, `--saved` starts with the readings that an
earlier run saved, and `--shots DIR` saves each page. It needs Linux, virt-manager 5, sshd, Xvnc, Xvfb
and `dbus-run-session`, and an otherwise idle computer. See the [results](../labs/virt-manager-latency.md).

## Live matrix

Run `scripts/e2e/live.py` on Linux (Python 3.10+, built Sortie binary) with a JSON case array. Default dry-runs the plan without running Sortie or creating state.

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

Replace targets with disposable infrastructure and run from the intended repo/workdir. Custom profiles need a shebang and local path (e.g. `./scripts/e2e/smoke.sh`). Each case specifies `backend` and `profile`, plus `host` (SSH), `provider` (on `PATH`) + optional non-secret `provider_options` (`KEY=VALUE` array). Cloud cases default to `tailcat` (check [Rendezvous](../rendezvous/README.md) for `gitref`/`tailnet` requirements and [Profiles](../profiles/README.md) for profile prerequisites).

Optional `args` pass to the profile; `env_file` holds secrets (args and `check` commands appear on argv). A case passes when `sortie wait` exits 0 or its `check` array succeeds via `sortie exec ID -- …` (include polling for long-lived workloads; shell cases require `check`, e.g. `["true"]`):

```json
{"name":"ssh-shell","backend":"ssh","host":"tester@disposable-host","profile":"shell","check":["true"]}
```

Cloud shells also require `--allow-cloud-shell` (Sortie requires `rm --force`); other cases use ordinary `rm` (which can refuse uncollected Gauntlet changes). Use disposable repos/clusters and budget for provider charges and side effects.

### Budgets and recovery

Defaults: 1 worker, ≤4 cases, fail-fast (including failed cleanup), 900s/case + 120s cleanup, 4,200s total (`--max-cases`, `--case-seconds`, `--cleanup-seconds`, `--total-seconds` override; plans exceeding total are rejected upfront). Timeouts send SIGINT then SIGKILL after ≤5s grace within the command budget.

Each case gets a fresh Sortie state dir under `--artifacts` (keep private: holds logs and recovery state) and launches with `--keep`. On success, failure, SIGINT, or SIGTERM, the runner removes exact recorded IDs (including pre-failure records), retrying failed removal once within the cleanup budget.

Process/provider failures (e.g. dying before recording an ID or losing provider access) can leave live resources incurring charges. Inspect saved state, recover known IDs with `XDG_STATE_HOME=/path/to/run/CASE/state sortie rm ID`, and follow [Recovery](../recovery.md) for missing IDs or unreachable resources.

Verify the runner offline with a fake Sortie:

```sh
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s scripts/e2e -p '*_test.py'
```

[Documentation](../README.md) · [Managed Nomad integration test](nomad.md)
