# Fleet workflows

## Compose

![compose up -d launches labeled replicas from sortie.yaml. compose wait downloads declared outputs and records a SHA-256 receipt. compose down removes a session with declared downloads only when that receipt matches the local outputs.](../assets/diagrams/fleet-compose.svg)

### Create a sortie.yaml project

Compose reads `sortie.yaml` in the current directory by default. Generate one with [`sortie compose init`](watch.md), or save the example below for two [Grok](../backend/grok.md) benchmarks. Review manifests before running: they execute scripts and upload files. Relative paths resolve from the invoking directory.

```yaml
services:
  renderer:
    profile: bench
    backend: grok
    replicas: 2
    labels:
      project: film
```

### Launch and collect results

Preview the plan with `sortie config`, then launch the replicas and wait for completion.

```sh
sortie config
sortie compose up -d
sortie compose ps
sortie compose logs
sortie compose wait
```

Compose runs detached and keeps machines, except services with `ttl`, which end on workload exit or deadline. `compose wait` collects declared downloads (skipping already-collected unchanged local copies); each session's `timeout` starts when `compose wait` reaches it, `--parallel` (default 4) at a time. Save other results before removal and preview targets first.

```sh
sortie compose --dry-run down
sortie compose --yes down
```

For declared downloads, `down` requires a collection receipt and verifies the output tree (including nested contents). If a session may have restarted during collection, `compose wait` fails without recording a receipt. Rerunning after a failed collection keeps matching local files, downloads missing ones, and never overwrites a differing file (move it aside first).

### Use a custom Sortiefile

A `Sortiefile` uses the same YAML format; pass `-f, --file PATH` on every command. Project labels depend on the absolute manifest path, so keep path and service names unchanged until cleanup.

```sh
sortie compose --file Sortiefile config
sortie compose --file Sortiefile up -d
sortie compose --file Sortiefile wait
sortie compose --file Sortiefile --dry-run down
sortie compose --file Sortiefile --yes down
```

Compose options work before or after the action, except `init`/`watch`-specific options go after it ([watch](watch.md)).

### Manifest fields

Each key under `services` names a service. The optional top-level [`pools` and `provisioning`](reconcile.md) sections control fleet size and provisioning limits.

| Service settings | YAML keys |
| --- | --- |
| [Machine and connection](../backend/README.md) | `backend`, `host`, `provider`, `connect_attempts` |
| [Workload](../profiles/README.md) | `profile`, [`profile_name`](../profiles/custom.md#name-a-script) (required for a script), `args`, `image`, `env_file`, `workdir` |
| Identity and scale | `labels`, `replicas` |
| [Transfers](#transfers-and-cleanup) | `upload` and `download` take lists of path mappings as in `run`. With multiple replicas, downloads go into separate subdirectories. |
| [Environment and readiness](environments.md) | `setup`, `cache`, `versions`, `lock`, `healthcheck` |
| [Profile verification](locks.md) | `profile_lock` |
| Lifecycle and [opt-in replacement](reconcile.md) | `timeout`, `ttl`, `restart`, `reconcile` |

## Identify a machine

```sh
sortie run -d --keep --name worker -l project=film bench
sortie rename worker renderer
sortie ps -q -f label=project=film -f profile=bench
sortie -o json inspect renderer
sortie exec renderer -- uname -a
sortie logs --follow=false --tail 20 renderer
```

Names start with an ASCII letter, use `[A-Za-z0-9._-]`, and are ≤63 chars (`bc-` is reserved for Grok agents). Names and labels appear in local session records and sortie-manager; keep secrets in SSH-uploaded env files. The first word after `exec`/`ssh` must be a session; use `exec -- COMMAND` or `ssh -- COMMAND` for the default session.

Filters combine with AND. `ps -q` skips machine probes unless status is needed; `ps --all=false` selects running machines. `inspect` probes machine and workload without resuming; `status` may resume a Grok agent turn. Use `resume ID` explicitly or `keepalive --interval 10m ID...` to poll periodically and reopen ended Grok turns promptly (stops when its foreground process exits). `ps --watch` refreshes every 5s and ~1s after Grok agent changes.

[Shell completion](../setup/completion.md) reads local names/IDs offline (`completion bash|zsh|fish|powershell`; in Bash 4+: `source <(sortie completion bash)`).

For prerequisites/references: `sortie help profile k0s`, `sortie help backend ssh`, `sortie help rendezvous tailnet`.

## Transfers and cleanup

```sh
sortie cp ./input.bin renderer:/tmp/input.bin
sortie cp -r renderer:/tmp/frames ./frames
sortie run --upload ./input:/tmp/input --download /tmp/result:./result --rm ./job.sh
```

Use new destination paths. Uploads run in order (a later one may target inside an earlier dir); workers on one SSH server need distinct destinations. Trailing `/` on `cp` destination appends source basename; remote paths without `/` or `~/` are relative to the login dir. Transfers stage through temp tar archives (needs disk space on both sides) and verify SHA-256 before publishing; remote hosts need `tar`, `sha256sum`/`shasum`, and GNU-compatible `mv -nT` for uploads. Only regular files and directories are supported; transfers preserve owner execute bit and restrict permissions to owner. Files outside the session dir survive removal on persistent SSH servers.

Scripts may write outputs under `artifacts/` in the default session workdir (`sortie artifacts ls ID`, `sortie artifacts pull ID ./out`, `sortie export ID ./out`). Keep cloud VMs with `--keep` for later retrieval. Docker bind-mounts only the session dir, not paths staged elsewhere on the host.

Managed foreground runs (`--download`, `--publish`, `--timeout`, `--ttl`, `--rm`) wait without attaching (watch logs in another terminal). `--download` destinations must be new and non-overlapping (checked before provisioning). `--timeout` stops the workload and keeps the session; `--ttl` starts at provisioning and triggers ordinary removal on completion or expiry (on Unix, a local monitor enforces TTL after a timeout unless downloads are pending). Required downloads run before removal; transfer failures keep the session for recovery. Cleanup never implies `rm --force`. Limits require the local process to stay alive (interrupting can leave the machine running; deadlines passing during host sleep apply on wake). `wait --timeout` bounds only the wait, exiting 124 (error kind `timeout`) on expiry.

`stop` ends the workload and tmux session, recording exit 143 if none existed. `start`/`restart` reuse a reachable machine's script and env, appending to the log (may repeat side effects; launch a new run for Gauntlet; shell has no workload; provider-released cloud machines cannot restart).

`history --since 24h` lists local observations; `events` prints and follows them. Clients log starts, observed exits, controls, and removals under `<state>/events/` (ID, time, backend, profile, action, exit code); repeated waits can duplicate exits, with no automatic retention. `recover ID` saves a reachable log. `history`, `events`, and `logs --saved` accept names or IDs (numeric ID only after removal). `recover --scan` lists untracked Grok agents without adopting or deleting them. See [recovery](../recovery.md).

## Batches

```sh
sortie run -d --replicas 4 --parallel 2 --name render -l role=worker --keep bench
sortie batch --label role=worker --parallel 2 exec -- uptime
sortie batch --label role=worker stats
sortie batch --label role=worker wait
sortie batch --label role=worker --dry-run rm
sortie batch --label role=worker --yes rm
```

Replica names get a 1-based suffix. Batches match exact labels (repeat `--label` for AND). Options go before or after the action, except `exec` requires them before. Default concurrency is 4; exit codes are reported per target. Also supports `logs` (snapshot), `stats` (snapshot), `start`, `stop`, and `restart`. Output caps at 256 KiB/target; overflow or partial failure fails the batch. Partial launch failures keep successful sessions. Removal preview lists targets only; actual removal checks connectivity and unpushed work.

## Telemetry

`sortie stats --no-stream ID` samples Linux CPU busy % (1s window), memory used/total, root FS used/total (KiB), and cumulative RX/TX bytes excluding loopback (omit `--no-stream` to stream). `top ID` lists processes without argv. `port ID 8080:80` forwards local to remote loopback while running (requires SSH `direct-tcpip`).

Sortie samples hosts over SSH without a monitoring agent; [Nomad workers](../profiles/nomad.md) also expose node/allocation metrics on loopback HTTP. To export worker OTLP telemetry, forward the endpoint (and headers only if required) via launch env:

```sh
sortie run -d -e OTEL_EXPORTER_OTLP_ENDPOINT gauntlet
```

The collector must be reachable from the worker, and Gauntlet/microagent builds must include OTLP export (verify receipt for both; version strings alone do not guarantee it). When an OTLP endpoint is set, Sortie appends `sortie.session.id`, `sortie.backend`, and `sortie.profile` resource attributes (leaving service naming, exporter config, and sampling to the worker); env values travel over SSH.

[sortie-manager](https://github.com/maci0/sortie-manager) keeps its SSH collector and Gauntlet loopback Prometheus scrape. Its authenticated metrics include `sortie_manager_machine_info` (`machine` = `sortie.session.id`, `backend`, `profile`, `state`; no names or user labels); the anonymous endpoint exposes only manager process metrics. No extra listener or inbound VM port is needed.

## Long-running services

Use distinct session names per service on one host and distinct ports for multiple Paseo instances. Managed Nomad server, worker, and manager dashboard are separate processes.

| Task | Command | What it checks |
| --- | --- | --- |
| Start the [Nomad server](../profiles/nomad.md) | `sortie nomad start` | Waits for a leader and reports HTTP/RPC endpoints |
| Start a worker | `sortie run -d --name worker nomad` | Waits for a ready client matching the session ID |
| Start [Paseo Bun](../profiles/paseo.md) | `sortie run -d --keep --name desk paseo` | Resolves latest stable release on the worker |
| Forward the daemon | `sortie port desk 7676:6767` | Holds a local SSH tunnel until interrupted |

Configure [Nomad TLS and ACLs](../nomad/security.md) before launching authenticated workers.

For on-demand scheduling, point `SORTIE_MANAGER_NOMAD` to a private catalog (`"managed": true`, `"port": 4646`, approved jobs) using the same Sortie state dir and private address for dashboard and launcher. Job submit/stop can wake the server; status reads leave it asleep. Manager shows per-allocation CPU/RSS (host disk/network stay on SSH). Stopping a job keeps its worker session; drain and remove workers to allow idle shutdown.

## Detached workloads on Unix

See [supervision](../sessions/supervision.md#detached-deadlines-and-ports) for deadlines, cleanup, reconnecting forwards, and monitor recovery; use `sortie health ID` for readiness and `sortie stats --all --no-stream` for fleet snapshots.

[Documentation](../README.md) · [Reproducible workers](environments.md) · [Sync and build caches](sync.md) · [Compose fleet management](reconcile.md)
