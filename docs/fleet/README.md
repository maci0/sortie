# Fleet workflows

## Compose

![compose up -d launches labeled replicas from sortie.yaml. compose wait downloads declared outputs and records a SHA-256 receipt. compose down removes a session with declared downloads only when that receipt matches the local outputs.](../assets/diagrams/fleet-compose.svg)

### Create a sortie.yaml project

Compose reads `sortie.yaml` in the current directory by default. Run [`sortie compose init`](watch.md) to generate it, or save the example below to run two benchmarks on [Grok](../backend/grok.md). Review manifests before use: they can run scripts and upload files. Relative paths resolve from the directory where you run Sortie.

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

Compose runs detached and keeps the machines, except those of services with a `ttl`, which end with the workload or at the deadline. `compose wait` collects declared downloads and skips results it already collected whose local copies are unchanged. A session's `timeout` starts when `compose wait` reaches that session, `--parallel` (default 4) at a time. Save any other results before removal. Review the targets before confirming.

```sh
sortie compose --dry-run down
sortie compose --yes down
```

For declared downloads, `down` requires a successful collection record and verifies the output tree, including nested file contents. If a session may have restarted during collection, `compose wait` fails and records nothing. After any failed collection, run it again: it keeps local copies whose files match the machine, downloads the missing ones and never replaces a different file. Move that one aside first.

### Use a custom Sortiefile

A file named `Sortiefile` uses the same YAML format. Supply `-f, --file PATH` on each command. The project label depends on the absolute manifest path, so keep the path and service names unchanged until cleanup.

```sh
sortie compose --file Sortiefile config
sortie compose --file Sortiefile up -d
sortie compose --file Sortiefile wait
sortie compose --file Sortiefile --dry-run down
sortie compose --file Sortiefile --yes down
```

Compose options work before or after the action, except that options specific to `init` or [`watch`](watch.md) go after it.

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

Names start with an ASCII letter, contain letters, digits, dots, underscores and dashes, and are at most 63 characters. The `bc-` prefix belongs to Grok agents. Names and labels are visible in the local session record and in sortie-manager. Keep secrets in the SSH-uploaded env file. The first word after `exec` or `ssh` must name a session. Use `exec -- COMMAND` or `ssh -- COMMAND` for the default session.

Filters combine with AND. `ps -q` skips machine probes unless a status is required. `ps --all=false` selects running machines. `inspect` probes a machine and its workload. `status` may also request a new Grok agent turn. Use `resume ID` for an explicit request or `keepalive --interval 10m ID...` to check periodically and reopen a Grok turn soon after it ends. `ps --watch` refreshes every 5 seconds and about a second after a Grok agent changes. Keepalive ends when its foreground process exits.

[Shell completion](../setup/completion.md) reads local names and IDs without contacting providers. Generate it with `completion bash`, `completion zsh`, `completion fish` or `completion powershell`. In Bash 4+, run `source <(sortie completion bash)`.

For prerequisites and references, use `sortie help profile k0s`, `sortie help backend ssh` and `sortie help rendezvous tailnet`.

## Transfers and cleanup

```sh
sortie cp ./input.bin renderer:/tmp/input.bin
sortie cp -r renderer:/tmp/frames ./frames
sortie run --upload ./input:/tmp/input --download /tmp/result:./result --rm ./job.sh
```

Use new destination paths. Uploads run in order: a later one can go inside an earlier directory. Workers on one SSH server need separate destinations. A trailing slash on a `cp` destination appends the source basename. SSH paths are relative to the remote login directory unless absolute or prefixed with `~/`. Transfers stage through temporary tar archives, so allow space on both machines, and compare SHA-256 digests before publishing. Remote hosts need tar, sha256sum or shasum, and GNU-compatible `mv -nT` for uploads. Only regular files and directories are supported. Transfers preserve owner execute permission and restrict access to the owner. Files staged outside the session directory survive removal on a persistent SSH server.

A script can put outputs under `artifacts/` in the default session working directory. Use `sortie artifacts ls ID` and `sortie artifacts pull ID ./out` or `sortie export ID ./out`. Keep a cloud VM with `--keep` for later retrieval. Docker sees the session directory through a bind mount. Staging elsewhere on the host does not mount that path into the container.

Managed foreground runs use `--download`, `--publish`, `--timeout`, `--ttl` or `--rm` and wait without attaching. Each `--download` destination must be new, and none may equal or contain an earlier one; `run` checks this before it starts a machine. Watch logs in another terminal. A timeout requests a stop and preserves the session. TTL starts at provisioning and requests ordinary removal on completion or expiry. After an earlier timeout, a local monitor applies the TTL on Unix, unless the run has downloads to collect. Required downloads run before removal. Transfer failures leave the session for recovery. Cleanup never implies `rm --force`. These limits require the local process to stay alive; interrupting the client can leave the machine running. A limit that passes while the computer sleeps applies when it wakes. `wait --timeout` limits only the wait. On expiry it exits 124 with error kind `timeout`.

`stop` targets the workload and tmux session. It publishes exit 143 if no exit code was recorded. `start` and `restart` reuse an existing script and its environment on a reachable machine. They append to the log. Repeating a script can repeat its external effects. Start a new run for Gauntlet. Shell sessions have no workload. Cloud machines released by their provider cannot restart.

`history --since 24h` shows local observations. `events` prints records and follows new ones. A client records starts, observed exits, controls and removals under the state directory's `events/` directory, with ID, time, backend, profile, action and exit code. Repeated waits can record the same exit. No automatic retention policy runs. `recover ID` saves a reachable log. `history`, `events` and `logs --saved` accept a name or ID. After removal, use the numeric ID. `recover --scan` lists untracked Grok agents without adopting or deleting them. See [recovery](../recovery.md).

## Batches

```sh
sortie run -d --replicas 4 --parallel 2 --name render -l role=worker --keep bench
sortie batch --label role=worker --parallel 2 exec -- uptime
sortie batch --label role=worker stats
sortie batch --label role=worker wait
sortie batch --label role=worker --dry-run rm
sortie batch --label role=worker --yes rm
```

Replica names gain a one-based suffix. Batches select an exact label. Repeat `--label` to require several. Options work before or after the action, except that `exec` needs them before it. Batches run at most four workers by default and report each exit code. Commands also include logs, start, stop and restart. Logs and stats are snapshots. Output is bounded to 256 KiB per target. An overflow or partial failure fails the batch. Successful sessions remain available after a partial launch failure. A removal preview lists targets only. Actual removal still checks connectivity and unpushed work.

## Telemetry

`sortie stats --no-stream ID` samples Linux CPU busy percentage over one second, memory used and total, root filesystem used and total in KiB, and cumulative receive and transmit bytes excluding loopback. Omit `--no-stream` for successive samples. `top ID` shows processes without their argument lists. `port ID 8080:80` forwards local loopback to the remote loopback while running, where SSH supports direct-tcpip.

Sortie can sample a host over SSH without a separate monitoring agent. The [Nomad worker](../profiles/nomad.md) also enables node and allocation metrics on its loopback HTTP API. To send worker telemetry to an existing collector, explicitly forward the endpoint through the launch environment. Forward headers only when the collector requires them.

```sh
sortie run -d -e OTEL_EXPORTER_OTLP_ENDPOINT gauntlet
```

The collector must be reachable from the worker. Use builds of Gauntlet and microagent with OTLP export support. Verify the collector receives both services: a version string alone does not establish that a build includes an exporter. Sortie appends `sortie.session.id`, `sortie.backend` and `sortie.profile` to the resource attributes when an OTLP endpoint is supplied. It leaves service naming, exporter settings and sampling to the worker. Environment values travel over SSH.

[sortie-manager](https://github.com/maci0/sortie-manager) keeps its existing SSH collector and Gauntlet loopback Prometheus scrape. Its authenticated metrics page includes `sortie_manager_machine_info` with machine, backend, profile and state. Match the machine label to `sortie.session.id`. Names and user labels stay out of this metric. The anonymous page exposes only manager process metrics. No additional listener or inbound VM port is required.

## Long-running services

Use separate session names for services on the same host. Choose distinct ports for multiple Paseo instances. A managed Nomad server, its worker and the manager dashboard are separate processes.

| Task | Command | What it checks |
| --- | --- | --- |
| Start the [Nomad server](../profiles/nomad.md) | `sortie nomad start` | Waits for a leader and reports the HTTP and RPC endpoints |
| Start a worker | `sortie run -d --name worker nomad` | Waits for the server to report a ready client with the matching session ID |
| Start [Paseo Bun](../profiles/paseo.md) | `sortie run -d --keep --name desk paseo` | Resolves the latest stable release on the worker |
| Forward the daemon | `sortie port desk 7676:6767` | Keeps a local SSH tunnel open until interrupted |

For authenticated connections, configure [Nomad TLS and ACLs](../nomad/security.md) before launching workers.

For on-demand scheduling, set `SORTIE_MANAGER_NOMAD` to a private catalog with `"managed": true`, `"port": 4646` and approved jobs. Use the same Sortie state directory and private address for the dashboard and launcher. Submitting or stopping a job can wake the server. Status reads leave it asleep. The manager shows per-allocation CPU and RSS. Host disk and network measurements still come from SSH. Stopping a job leaves its worker session available. Drain workers and remove their sessions to allow idle shutdown.

## Detached workloads on Unix

Use [supervision](../sessions/supervision.md#detached-deadlines-and-ports) for deadlines, cleanup, reconnecting loopback forwards and monitor recovery. Check readiness with `sortie health ID` and sample the fleet with `sortie stats --all --no-stream`.

[Documentation](../README.md) · [Reproducible workers](environments.md) · [Sync and build caches](sync.md) · [Compose fleet management](reconcile.md)
