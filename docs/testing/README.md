# Local SSH end-to-end tests

Related checks cover [providers](provider.md), [Nomad](nomad.md), [service profiles](services.md) and [login startup](login.md).

Run from the checkout.

```sh
scripts/e2e/ssh.sh
```

Use Linux with the repository's Go toolchain and dependencies already cached,
plus Bash, tmux, GNU tar, coreutils and procps. The runner builds the CLI from
the current checkout with module downloads disabled. To rerun one case, pass
a Go test filter such as `-run '^TestLocalSSH$/^transfer_interruptions$'`.

Each case starts the repository's SSH test daemon on an ephemeral loopback
port with a generated key pair and a pinned host key. The CLI and remote shell
use separate temporary homes, and workloads run on a private tmux socket.
The TCP relay interrupts transfers and simulates an unavailable SSH endpoint.
The harness requires no SSH account, agent, system daemon or firewall changes.

The cases check:

- Interrupted uploads and downloads leave the destination unpublished.
  A retry publishes the original bytes.
- Three SSH workloads provision concurrently. Label-scoped batch removal
  overlaps SSH connections, wipes the selected sessions and leaves an
  unlabelled session reachable.
- Interrupted provisioning rolls back the recorded session and remote setup.
  A fresh launch succeeds after the connection recovers.
- Interrupting log collection during removal preserves the prior saved log
  and remote data. A retry saves the full log and removes the session.
- Removal fails safely during a local SSH outage and succeeds after
  connectivity returns.
- Compose runs local Bash setup scripts in order on the guest, then launches
  the workload. A failed first health probe retries and succeeds in the
  configured guest working directory before `compose up` returns.
- With `SORTIE_RESTART_RETRIES=2`, a persistently failing detached workload
  runs once and retries twice. The supervisor clears its plan and `wait`
  reports the final exit status.
- SSH sync uploads a new tree, a same-size content change, and then zero
  files on an unchanged rerun. It preserves the unchanged file's timestamp
  and a guest-only file.
- Detached runs return before their eight-second deadlines. TTL removes the
  session. Timeout stops the workload and keeps the session available for
  `wait` and explicit removal.

The daemon runs real SSH exec and transfer commands as the local user. The harness excludes interactive PTYs and cloud provider behavior.

## Address report over public relays

```sh
scripts/e2e/rendezvous.sh
```

Runs the bootstrap and the boot terminal's script on this Linux host as a VM would, reports the
address to a launcher over tailcat's public relays, and logs in over SSH. It starts no cloud VM. It
needs outbound access to `tailcat.dev` and the relays, and downloads the pinned tailcat release.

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

Use `scripts/e2e/live.py` on Linux with Python 3.10+ and a locally built
Sortie binary. Supply a JSON array with one workload per case. By default, the runner prints the plan without starting Sortie or creating state.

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

Replace the example targets with dedicated disposable infrastructure. Run from
the intended repository or working directory. A custom profile must have a
shebang and a local path such as `./scripts/e2e/smoke.sh`. Each named case selects its
backend and profile. Use `host` for SSH and `provider` for a provider
executable already on PATH. Pass non-secret provider settings in a
`provider_options` array of `KEY=VALUE` entries. Cloud cases default to tailcat.
Gitref requires a private GitHub origin and push access from the VM. Tailnet requires the
backend's runtime secret and a launcher on the tailnet. Check the supported
combinations and trust requirements in [Rendezvous](../rendezvous/README.md).
Check profile-specific prerequisites in [Profiles](../profiles/README.md).

Optional `args` are passed to the profile as individual arguments.
An optional `env_file` holds the profile environment. Store secrets there
or use the backend's documented credential sources. Workload arguments and
check commands are visible in process arguments. A case passes when
`sortie wait` returns zero or when its optional `check` array succeeds via
`sortie exec ID -- …`. Use a readiness check for long-lived workloads and
include any polling in that check. A shell case can check SSH execution by
running `true`:

```json
{"name":"ssh-shell","backend":"ssh","host":"tester@disposable-host","profile":"shell","check":["true"]}
```

A shell requires `check`. Cloud shells also require `--allow-cloud-shell`
for execution because Sortie requires `rm --force` to release them. Other
cases always use ordinary `rm`, which can refuse to discard uncollected
Gauntlet changes. Use a disposable repo and dedicated cluster for profiles
that can create external state. Budget for provider charges and any external
registration or profile side effects.

### Budgets and recovery

By default, one worker attempts up to four cases and
stops on the first failure, including failed cleanup. Each case has 900
seconds for launch and its check, plus 120 reserved seconds for cleanup.
`--max-cases`, `--case-seconds`, `--cleanup-seconds` and `--total-seconds`
adjust those budgets. The default total is 4,200 seconds. A plan whose cases
and cleanup reservations exceed the total is rejected before running.
Timeouts use SIGINT followed by SIGKILL if needed, with up to five seconds
of grace inside the command budget.

Each case gets its own fresh Sortie state directory under `--artifacts`.
The launcher uses `--keep` for verification. On success,
failure, SIGINT or SIGTERM, the runner attempts removal by the exact IDs
recorded in that case, including records written before a failed launch.
It retries a failed removal once within the cleanup budget. Private command
logs and recovery state remain in the new artifacts directory; keep it
private.

A process or provider failure can leave resources that outlive the runner,
especially if the process dies before recording an ID or loses access to the
provider during cleanup. Inspect that case's saved state before another run.
Recover an identified session with
`XDG_STATE_HOME=/path/to/run/CASE/state sortie rm ID` and follow
[Recovery](../recovery.md) for missing IDs or unreachable resources. Provider
charges and remote execution can continue until cleanup completes.

To verify the runner locally with a fake Sortie process, run:

```sh
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s scripts/e2e -p '*_test.py'
```

[Documentation](../README.md) · [Managed Nomad integration test](nomad.md)
