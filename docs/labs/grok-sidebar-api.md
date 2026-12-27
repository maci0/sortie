# Grok sidebar and machine API

Studied 2026-12-25 with grok CLI 2.0.25. Documents the undocumented RPCs behind the grok TUI cloud-agent sidebar, same-service VM file RPCs, and [what Sortie uses](#what-sortie-uses). Routes may change without notice.

## Findings

- **Live status:** `StreamBackgroundComposerUpdates` sends an initial list then live change events, resumable via cursor.
- **Files without SSH:** `ReadMachineTextFile`, `ListMachineDirectory`, and `WriteMachineTextFile` work with Sortie's login before tailcat is up.
- **SSH address file:** reading `/tmp/tc.log` returned the address 4.3 s before Sortie's rendezvous report arrived.
- **Paging:** `nextPageToken` pages past 1,000 agents.
- **File-read keepalive:** Grok suspends idle VMs after ~15 min; file reads every 5 or 10 min kept VMs awake for 4 h without an agent turn, and one read wakes a suspended VM ([idle VM](#idle-vm)).

## Method

1. Ran `grok --debug --debug-file FILE` to log TUI backend paths, durations, and sizes.
2. Split `~/.grok/runtime/HASH/host-dist/bin/xai-grok-agent-host.cjs` (3,427 modules; 59 in `cloud-session-host`) for protobuf names, field numbers, and types.
3. Read full service def from `cursor-worker/380.index.js` (308 methods; daemon keeps 30; see [all services](grok-protobuf-api.md)).
4. Called Connect JSON RPCs with `cursor::session` (`backend.rpc`): reads on account agents; writes/pauses only on 2 disposable shell VMs (since removed); skipped `Admin*` and token-returning methods, except `GetMachine`, whose tokens were neither printed nor used. Later tests used more disposable VMs, each named below.

CLI 2.0.15 has the same three RPCs (sidebar is newer than the API).

## How the sidebar gets its rows

```text
TUI (Rust) -- agent.v1.AgentHostService/WatchSessions --> daemon (Node, ~/.grok/agent-host/daemon-PID.sock)
daemon -- aiserver.v1.BackgroundComposerService/StreamBackgroundComposerUpdates --> api2.cursor.sh
```

The TUI also calls `ListBackgroundComposers` and `ListProjectSubtrees` itself at startup. The daemon runs only while a grok process does, so Sortie should call the backend directly.

The sidebar opens by default on terminals of 140 columns or more. `Ctrl+B` toggles it and `[ui] sidebar_default_open = false` keeps it closed.

| Row | Source |
|---|---|
| Title | `name` |
| Age | `lastMessageActivityAtMs`, else `updatedAtMs`, else `createdAtMs` |
| Awaiting input | `hasPendingInteraction` |
| Running | `workflowStatus` is `RUNNING`, `WAITING_FOR_BACKGROUND_WORK` or `NOT_YET_STARTED` |
| Idle | any other status. `ERROR` also marks the last turn failed |

The daemon hides killed agents, subagents, side chats, agents of other team members and some internal sources. Projects have their own list.

## Update stream

`POST /aiserver.v1.BackgroundComposerService/StreamBackgroundComposerUpdates` is a Connect server stream. With `Content-Type: application/connect+json`, request and responses are messages with a 5-byte prefix: one flag byte and a big-endian 32-bit length. Flag `2` marks the final message.

```json
{"snapshotN": 100, "snapshotIncludeArchived": true, "resumeCursor": "v1:1798142186741-0"}
```

Omit `resumeCursor` to start with a snapshot.

| Response | Content |
|---|---|
| `snapshot` | `list` (a `ListBackgroundComposersResponse`) and `resumeCursor` |
| `event` | `event` and `resumeCursor` |
| `heartbeat` | `resumeCursor` |

| Event field | Values |
|---|---|
| `bcId` | agent ID |
| `kind` | `CREATED`, `STATUS_CHANGED`, `ARCHIVED`, `UNARCHIVED`, `METADATA_CHANGED`, `DELETED`, `UNREAD_CHANGED`, `MACHINE_PRESSURE_CHANGED` and eight others, each prefixed `BACKGROUND_COMPOSER_UPDATE_KIND_` |
| `workflowStatus` | `RUNNING`, `IDLE`, `ERROR`, `ARCHIVED`, `EXPIRED`, `NOT_YET_STARTED`, `WAITING_FOR_BACKGROUND_WORK`, each prefixed `CLOUD_AGENT_WORKFLOW_STATUS_` |
| `isArchived`, `hasPendingInteraction`, `updatedAtMs`, `lastMessageActivityAtMs`, `source` | as in the list |
| `machinePressure` | `NONE` or `HIGH`. Not seen in a live event |

In a 100 s test: 100-agent snapshot (101 KB) arrived at 1.4 s, heartbeats every 10 s, 87 deletion events streamed live; reconnecting with the last cursor replayed missed events immediately without a snapshot. In a 2nd test, 4 events arrived 0.15–1.2 s (median 0.2 s) after `updatedAtMs`. `snapshotN: 1` trims the initial message to 1.4 KB.

Daemon treats 90 s silence as dead, reconnects with 1–30 s full-jitter backoff, falls back to 30–90 s list polling after 3 failures (dropping cursor). Events matching the resumed cursor are duplicates.

## Agent list

`ListBackgroundComposers` pages in two ways:

| Request | Next page | Repeats |
|---|---|---|
| `usePageTokens: true` | `pageToken` from `nextPageToken` | none in 40 agents |
| `lastMessageActivityAtMsOffset` | `nextPageOffset` | the agent at the boundary |

`archivedFilter: "ARCHIVED_FILTER_EXCLUDE_ARCHIVED"` was honored. `bcId` with `n: 1` reads one agent.

## VM files

| RPC | Request | Response |
|---|---|---|
| `ListMachineDirectory` | `bcId`, `path`, `includeHidden` | `entries`: `name`, `path`, `type`, `sizeBytes`, `modifiedAtUnixMs` |
| `ReadMachineTextFile` | `bcId`, `path` | `content` |
| `WriteMachineTextFile` | `bcId`, `path`, `content` | empty |
| `ReadMachineBinaryFile` | `bcId`, `path` | `content` (bytes). Not called |
| `ExportMachineFile` | `bcId`, `path` | stream. Not called |

They run on the VM as its ordinary user (UID 1000), the user Sortie logs in as.

| Test | Result |
|---|---|
| Write and read back in `/tmp` and `/workspace` | works. New files get mode 0644 |
| 64 KB and 2 MB | works, 1.4 s and 2.6 s each way |
| Missing parent directory, `~/` path | 404, `Directory not found` |
| Relative path, `/etc`, `/run` | 403, `Permission denied` |
| `/proc/meminfo`, `/proc/loadavg`, `/proc/uptime` | readable |
| Latency | about 0.85 s on a new connection, 0.4 s on an open one, with occasional calls of 1 to 3.5 s |

Paths must be absolute. Anyone with the Grok login can read what that user can read, the agent daemon's tokens in `/proc` included.

### Startup

| Event | First VM | Second VM |
|---|---:|---:|
| Agent recorded | 4.5 s | 3.3 s |
| `GetMachine` answers | 8.3 s | |
| Files readable | 10.7 s | 10.6 s |
| Address readable in `/tmp/tc.log` | | 40.1 s |
| Sortie receives the address | | 44.4 s |
| `sortie run` returns | 29.2 s | 47.9 s |

Times from `sortie run` start (`--rendezvous=tailcat`); the 30 s gap is agent time.

404 (`not_found`) errors are transient during boot (`NO_VM_CONNECTION_INFO_YET`, `MACHINE_NOT_PROVISIONED`, `Background composer not found.`, `pod not found in backgroundComposerPod kv`); `FILE_NOT_FOUND` means the VM is up before bootstrap ran.

### Idle VM

Pausing a shell VM (`PauseBackgroundComposer`) for 25 min advanced `/proc/uptime` 775 s in 1,511 s (~13 min idle before suspension). `GetMachine` + file read woke it (3.3 s read, files intact, SSH up 20 s later, agent still `FINISHED`/`IDLE`, no turn); subsequent `WakeBackgroundComposer` returned `signaled: true` with no visible effect. (Earlier run excluded after an unknown Sortie process sent a follow-up at 6 min.)

Four disposable agents (2026-12-25) replied `OK` and ended their turn, then received one call type for 40 min (suspended uptime freezes):

| Call | Clock | Uptime grew by | Suspended |
|---|---:|---:|---|
| none | 2,403 s | 919 s | yes (~15 min) |
| `GetMachine` every 60 s | 2,441 s | 905 s | yes (~15 min) |
| `ReadMachineTextFile` every 60 s | 2,443 s | 2,442 s | no |
| `ReadMachineTextFile` every 300 s | 2,410 s | 2,410 s | no |

File reads kept idle VMs awake (`GetMachine` did not) and woke both suspended VMs in 1.8–1.9 s without `GetMachine` or a new turn (1 VM/variant).

A 4-hour run (`run-251312`, 2026-12-25, 8 disposable shell VMs, all removed) tested 5- and 10-min reads, active work (`go clean -cache && go build ./... && go test` + 60 s `curl`), an offline gap, and no reads, logging wall clock and `/proc/uptime` every 5 s:

| VM | Keepalive | Uptime at end | Gaps > 10 s | Work cycles | Result |
|---|---|---:|---|---:|---|
| `work-5m-a` | read every 5 min | 14,448 s | none (2,883 lines) | 46 | awake 4 h |
| `work-5m-b` | read every 5 min | 14,448 s | none (2,883 lines) | 47 | awake 4 h |
| `idle-5m` | read every 5 min (idle) | 14,443 s | none (2,883 lines) | 0 | awake 4 h |
| `work-10m` | read every 10 min | 14,450 s | none (2,883 lines) | 46 | awake 4 h |
| `hold` | agent foreground hold | 14,464 s | none (2,881 lines) | 46 | awake 4 h |
| `bg` | agent background `wait.sh` | 14,497 s | none (2,893 lines) | 47 | awake 4 h |
| `offline` | reads paused 90.9–151.0 min | 11,461 s | 2,991 s at 6,051 s uptime | 37 | paused ~10 min after last read; resumed intact (`dmono` 5.1 s) |
| `work-none` | none (local work + 5 s `/proc/uptime`) | 925 s | 13,526 s at 915 s uptime | 3 | paused 14.9 min after start; resumed on final read (`dmono` 5.2 s) |

First read after pause succeeded on attempt 1: `offline` 200 in 3.3 s (SSH back 7.3 s), `work-none` 3.0 s (SSH back 11.2 s). Working VMs logged `rc=1` from an unrelated `profile_k0s_stop_test.go:142` failure while `net=0` passed. Untested: >4 h runs, >10 min intervals.

**From inside the VM:** only Grok API calls reset idle suspension (local work, `curl`, and local `/proc/uptime` reads do not; `work-none` paused at 14.9 min). Grok's account login must not be placed on VMs, and VM-resident tokens [are refused](grok-token-usage.md). In-VM options are the agent's [wait command](grok-hold-prompt.md#holding-the-vm) (1.6 model steps/h) or an agent-started background `wait.sh` (`bg`, awake 4 h).

## Other calls

| RPC | Result with Sortie's login |
|---|---|
| `GetMachine` | pod ID, cluster, a PTY token, tokens for ports 6080 and 26054 to 26058, and which of terminal, desktop, ports and file writes are available. `portTokenPorts` asks for more ports. The CLI holds no client for the PTY or ports and no host name for them, so neither was tried |
| `GetBackgroundComposerInfo` | also returns `usedEnvironmentBuild.bootInfo` (build ID, creation time, `resolution`), `startupWarnings`, `startError` and `permanentError`. The last three were absent on a healthy VM, and [failed starts](grok-protobuf-api.md#starts-that-fail) set them |
| `GetEnvironmentActiveBuild` | the build new VMs boot, by `environmentPublicId` |
| `GetTurnSummaryBackgroundComposer` | a short text on the last turn |
| `ListPendingFollowups` | follow-ups not yet delivered. Empty here |
| `PauseBackgroundComposer` | ends the turn. The agent read `FINISHED` and `IDLE` 5 s later |
| `GetCloudAgentRunForDashboard` | creation time, trigger, repository and status. No token counts |
| `GetMachineResourceUsage` | 403, `Machine resources are not enabled for this agent` |
| `GetBackgroundComposerVmUsage` | 401, `This endpoint is only available to developers` |
| `ListDetailedBackgroundComposers` | 400, `requires a recognized client version` |
| `GetBackgroundComposerTimings` | 200, empty |
| `AttachBackgroundComposerLogs` | [boot events](grok-protobuf-api.md#boot-events) of one VM |

`StartBackgroundComposerFromSnapshot` has fields Sortie does not send: `name` (50), `run_env_vars` (111), `agent_env_vars` (156) and `requested_environment_build_id` (116). Only the last was tried, with an unknown ID, which Grok refuses. `devcontainer_starting_point.environment_json_override` replaces the environment [for one launch](grok-protobuf-api.md#starts-that-fail). The [secrets rule](../../AGENTS.md) keeps secrets out of all of them and out of `WriteMachineTextFile`.

## What Sortie uses

| Use | How | Without the API | Code |
|---|---|---|---|
| Address from the VM | A launch reads `/tmp/sortie-tailcat-TOPIC.current/tc.log` every 2 s, and every 10 s after 3 minutes, beside the [rendezvous](../rendezvous/README.md#what-the-channel-controls). The first address wins. `sortie recover ID` does the same for an [interrupted launch](../recovery.md#first-steps) | The rendezvous alone | `grok_machine.go`, `grok_launch_watch.go` |
| Status stream | A launch, `ls --watch` and `keepalive` each follow one stream for all agents. `keepalive` waits 5 s after a turn ends, since `rm` ends it too, and reopens an agent's turn at most once a minute | Polls: between address reads, every 5 s and at each `--interval` | `grok_feed.go` |
| Why a launch is stuck | The error ends with the stage the log or its absence shows, and with what the [boot events](grok-protobuf-api.md#boot-events) report | The agent's status and last message | `readBootLog`, `bootTrouble` |
| Whether the agent ran the setup | Once its turn ends without an address, a launch reads `/tmp/sortie-tailcat-TOPIC.lock`, which the bootstrap opens first. If it is missing, the agent [declined](../backend/grok.md#if-ssh-setup-stops) | The wording of its reply | `setupNeverRan` |
| Every agent | `listGrokAgents` follows `nextPageToken` for up to 50 pages of 1,000 | `ls` keeps a partial list, `doctor` and `recover --scan` refuse it | `grok_agents.go` |
| Keep a VM awake, or wake it | `keepalive --no-turn` reads `/proc/uptime` every 5 minutes. `ssh`, `exec` and other explicit SSH commands read it once when the first connection fails | `keepalive` with follow-ups | `Wake` in `grok_machine.go` |
| Announce a `boot` launch | Sortie writes its listener's address to `/tmp/TOPIC.listener`, which the [boot terminal](../rendezvous/boot.md#bootstrap) waits for | The agent starts SSH | `grok_boot.go` |

The code is in `internal/backend`. The commands that follow the stream are in `internal/cli/cmds.go` and `internal/cli/workload.go`.

### Trials

All on 2026-12-25 with shell VMs of one repository, launched 1.3 s apart unless noted, since removed. Times count from the start of `sortie run`.

| Launch | VMs | Ready |
|---|---:|---|
| `--rendezvous=tailcat`, before | 5 | 36.2 to 108.8 s |
| `--rendezvous=boot` with the tailcat gate of 0.36.0 | 5 | 16.9, 18.1, 18.2, 18.3, 23.5 s |
| `--rendezvous=boot` with the file | 5 | 14.2, 14.2, 14.3, 14.8, 16.7 s |
| The same as default, 1.5 s apart | 40 | 14.0 to 20.8 s, median 17.0 s |

- **Slow `boot` launches:** 7/39 default launches took 39–49 s after Sortie misread `pod not found in backgroundComposerPod kv` as a refusal and stopped announcing (forcing agent fallback; logged on 1, 2 had no boot note, 4 uninspected). Post-fix: 40/40 launches (2 s apart) took 15.1–24.3 s (median 16.7 s), including 2 hitting that error.
- **Address:** across the 5 `tailcat` launches, the log held the address 0.0, 1.6, 1.9, 2.2, and 12.5 s before the report arrived (last lost its 1st report). 4 launches with vs 4 without took 23–85 s vs 24–46 s (agent-dominated; slowest had 1 refusal).
- **Refusals:** all 40 default-boot agents ran the wait and held >3 min. Pre-snapshot launch fell back to agent SSH (43.4 s). One agent instructed via `--message` declined at ~90 s; SSH stayed up and `status`/`keepalive` warned.
- **Recovery:** 3 launchers `SIGKILL`ed after agent start: `sortie recover` connected 41 s after kill #1, in 6 s when started 106 s after kill #2, and 34 s after kill #3 (`bench`: SSH worked, no profile ran, journal stayed `setup`).
- **Stream:** after turn end, `ls --watch` updated in 1.3 s and `keepalive` reopened within 9 s (1 follow-up).
- **Untested live (unit-tested):** real timeout stage, >1,000-agent list, server-refused stream.

[Protobuf definitions](grok-protobuf-api.md) · [Grok dashboard API](grok-dashboard-api.md) · [What a Grok launch leaves to the agent](grok-launch-determinism.md) · [Grok backend](../backend/grok.md) · [Documentation](../README.md)
