# Fleet workflows

## Compose

![compose up -d launches replicas; compose wait downloads outputs + SHA-256 receipt; compose down verifies receipt](../assets/diagrams/fleet-compose.svg)

### Create a sortie.yaml project

Default: `./sortie.yaml` (generate: [`sortie compose init`](watch.md); example: 2 [Grok](../backend/grok.md) benchmarks). Review manifests first (executes scripts, uploads files). Relative paths resolve from cwd.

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

Preview (`sortie config`), launch, wait:

```sh
sortie config
sortie compose up -d
sortie compose ps
sortie compose logs
sortie compose wait
```

Detached; keeps machines unless `ttl` set (ends on exit/deadline). `compose wait` collects declared downloads (skips unchanged local copies); per-session `timeout` starts when reached, `--parallel` (default 4). Save other outputs, preview before removal:

```sh
sortie compose --dry-run down
sortie compose --yes down
```

Declared downloads: `down` requires receipt + output-tree (incl. nested) verification. Suspected restart mid-collection fails `compose wait` without receipt. Retry keeps matching local files, fetches missing, never overwrites differing (move aside first).

### Use a custom Sortiefile

Same YAML; pass `-f`/`--file PATH` on every command. Project labels depend on absolute manifest path; keep path/service names unchanged until cleanup.

```sh
sortie compose --file Sortiefile config
sortie compose --file Sortiefile up -d
sortie compose --file Sortiefile wait
sortie compose --file Sortiefile --dry-run down
sortie compose --file Sortiefile --yes down
```

Compose flags work before/after action (`init`/`watch` flags: after only, [watch](watch.md)).

### Manifest fields

`services` keys name services. Optional top-level [`pools`/`provisioning`](reconcile.md) bound scale/provisioning; [`relay`](../profiles/relay.md#compose) connects the services through one machine.

| Setting | YAML keys |
| --- | --- |
| [Machine/connection](../backend/README.md) | `backend`, `host`, `provider`, `provider_opts` (mapping of `--provider-opt` keys to values), `connect_attempts` |
| [Workload](../profiles/README.md) | `profile`, [`gauntlet_agent`](../profiles/gauntlet.md#review-with-antigravity), [`profile_name`](../profiles/custom.md#name-a-script) (required for scripts), `args`, `image`, `env_file`, `workdir` |
| Identity/scale | `labels`, `replicas` |
| [Transfers](#transfers-and-cleanup) | `upload`, `download` (path-mapping lists like `run`; multi-replica downloads → separate subdirs) |
| [Env/readiness](environments.md) | `setup`, `cache`, `versions`, `lock`, `healthcheck` |
| [Profile verify](locks.md) | `profile_lock` |
| Lifecycle/[replace](reconcile.md) | `timeout`, `ttl`, `restart`, `reconcile` |

## Identify a machine

```sh
sortie run -d --keep --name worker -l project=film bench
sortie rename worker renderer
sortie ps -q -f label=project=film -f profile=bench
sortie -o json inspect renderer
sortie exec renderer -- uname -a
sortie logs --follow=false --tail 20 renderer
```

- Names: ASCII letter start, `[A-Za-z0-9._-]`, ≤63 chars (`bc-` reserved for Grok). Stored in local records + sortie-manager; keep secrets in SSH-uploaded env files. First word after `exec`/`ssh` MUST be a session (`exec -- COMMAND` / `ssh -- COMMAND` for default).
- Filters AND-combine. `ps -q` skips probes unless status needed; `ps --all=false` = running; `ps --watch` refreshes 5s (~1s on Grok changes). `inspect` probes without resuming; `status` may resume Grok turn. Explicit: `resume ID` or `keepalive --interval 10m ID...` (polls/reopens ended Grok turns; stops on foreground exit).
- [Completion](../setup/completion.md): offline local names/IDs (`completion bash|zsh|fish|powershell`; Bash 4+: `source <(sortie completion bash)`).
- Help: `sortie help profile k0s`, `sortie help backend ssh`, `sortie help rendezvous tailnet`.

## Transfers and cleanup

```sh
sortie cp ./input.bin renderer:/tmp/input.bin
sortie cp -r renderer:/tmp/frames ./frames
sortie run --upload ./input:/tmp/input --download /tmp/result:./result --rm ./job.sh
```

- New dest paths required. Uploads run sequentially (later may target inside earlier dir); shared SSH hosts need distinct dests. Trailing `/` on `cp` dest appends basename; remote paths without `/` or `~/` are login-dir relative. Temp-tar staged (needs disk space both sides), SHA-256 verified pre-publish; remote needs `tar`, `sha256sum`/`shasum`, GNU `mv -nT` (uploads). Regular files/dirs only; preserves owner `+x`, owner-only perms. Files outside session dir survive removal on persistent SSH hosts.
- Artifacts: scripts may write `artifacts/` in default session workdir (`sortie artifacts ls ID`, `sortie artifacts pull ID ./out`, `sortie export ID ./out`). Cloud VMs: `--keep` for later retrieval. Docker bind-mounts session dir only.
- Managed foreground (`--download`, `--publish`, `--timeout`, `--ttl`, `--rm`) waits without attaching (watch logs separately). `--download` dests MUST be new, non-overlapping (pre-provision check). `--timeout` stops workload, keeps session. `--ttl` starts at provisioning, runs ordinary removal on exit/expiry (Unix monitor enforces TTL post-timeout unless downloads pending). Required downloads precede removal; transfer failure keeps session. Cleanup never implies `rm --force`. Limits need live local process (interrupt may leave machine running; sleep-missed deadlines fire on wake). `wait --timeout` bounds wait only, exits 124 (error kind `timeout`).
- `stop`: ends workload + tmux, records exit 143 if none. `start`/`restart`: reuses reachable machine script/env, appends log (may repeat side effects; new run for Gauntlet; `shell` has no workload; released cloud VMs cannot restart).
- `history --since 24h` lists local observations; `events` prints/follows `<state>/events/` (ID, time, backend, profile, action, exit code; starts/exits/controls/removals; repeated waits may duplicate exits; no auto-retention). `recover ID` saves reachable log. `history`/`events`/`logs --saved` accept name or ID (after removal, numeric ID only). `recover --scan` lists untracked Grok agents without adopting/deleting. See [recovery](../recovery.md).

## Batches

```sh
sortie run -d --replicas 4 --parallel 2 --name render -l role=worker --keep bench
sortie batch --label role=worker --parallel 2 exec -- uptime
sortie batch --label role=worker stats
sortie batch --label role=worker wait
sortie batch --label role=worker --dry-run rm
sortie batch --label role=worker --yes rm
```

1-based replica suffixes. Exact label match (repeat `--label` for AND). Flags before/after action (`exec`: before only). Default concurrency 4; per-target exit codes. Also: `logs`/`stats` (snapshots), `start`, `stop`, `restart`. 256 KiB/target output cap; overflow or partial failure fails batch. Partial launch keeps successful sessions. Removal preview lists targets only; actual removal checks connectivity + unpushed work.

## Telemetry

`sortie stats --no-stream ID`: Linux CPU busy % (1s), mem used/total, root FS used/total (KiB), cumulative RX/TX bytes excl. loopback (omit `--no-stream` to stream). `top ID`: processes without argv. `port ID 8080:80`: local→remote loopback forward while running (SSH `direct-tcpip`).

SSH-sampled, agentless; [Nomad workers](../profiles/nomad.md) also expose node/alloc metrics on loopback HTTP. Export OTLP via launch env (endpoint; headers only if needed):

```sh
sortie run -d -e OTEL_EXPORTER_OTLP_ENDPOINT gauntlet
```

Collector MUST be worker-reachable; Gauntlet/microagent builds MUST include OTLP export (verify receipt, not version strings). With OTLP endpoint set, Sortie appends `sortie.session.id`, `sortie.backend`, `sortie.profile` resource attrs (worker owns service name/exporter/sampling); env travels over SSH.

[sortie-manager](https://github.com/maci0/sortie-manager) keeps SSH collector + Gauntlet loopback Prometheus scrape. Auth metrics include `sortie_manager_machine_info` (`machine`=`sortie.session.id`, `backend`, `profile`, `state`; no names/user labels); anonymous endpoint = manager process metrics only. No extra listener/inbound VM port.

## Long-running services

Distinct session names per service on one host; distinct ports per Paseo instance. Managed Nomad server, worker, manager dashboard are separate processes.

| Task | Command | Checks |
| --- | --- | --- |
| [Nomad server](../profiles/nomad.md) | `sortie nomad start` | Leader ready; HTTP/RPC endpoints |
| Worker | `sortie run -d --name worker nomad` | Ready client matching session ID |
| [Paseo Bun](../profiles/paseo.md) | `sortie run -d --keep --name desk paseo` | Latest stable release on worker |
| Forward daemon | `sortie port desk 7676:6767` | Local SSH tunnel until interrupt |

Configure [Nomad TLS/ACLs](../nomad/security.md) before authenticated workers. On-demand scheduling: `SORTIE_MANAGER_NOMAD` → private catalog (`"managed": true`, `"port": 4646`, approved jobs) sharing user, Sortie binary, state dir, and private address for dashboard/launcher. Job submit/stop wakes server; status reads leave asleep. Manager shows per-alloc CPU/RSS (host disk/net via SSH). Stopping a job keeps worker; drain+remove workers for idle shutdown.

## Detached workloads on Unix

See [supervision](../sessions/supervision.md#detached-deadlines-and-ports) (deadlines, cleanup, reconnecting forwards, monitor recovery); `sortie health ID` (readiness); `sortie stats --all --no-stream` (fleet snapshots).

[Documentation](../README.md) · [Reproducible workers](environments.md) · [Sync and build caches](sync.md) · [Compose fleet management](reconcile.md)
