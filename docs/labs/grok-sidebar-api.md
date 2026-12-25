# Grok sidebar and machine API

Studied 2026-12-25 with grok CLI 2.0.25. The sidebar of the grok TUI lists cloud agents, so every Sortie VM appears there. This page records the RPCs behind it, the others in the same service that reach a VM, and [what Sortie uses](#what-sortie-uses). The routes are undocumented and may change without notice.

## Findings

- **Live status.** `StreamBackgroundComposerUpdates` sends a list of agents, then each change as it happens. A cursor resumes it after a disconnect.
- **Files without SSH.** `ReadMachineTextFile`, `ListMachineDirectory` and `WriteMachineTextFile` work on a running VM with the login Sortie already uses. They answered before tailcat was up.
- **The SSH address is one of those files.** Reading `/tmp/tc.log` gave the address 4.3 s before Sortie's own report arrived.
- **Paging works.** Page tokens reach past the 1,000 agents of one request.
- **File reads keep a VM awake.** Grok suspends the VM of an idle agent after about 15 minutes. File reads every 5 or 10 minutes prevented that for 4 hours without an agent turn, and one read wakes a suspended VM ([idle VM](#idle-vm)).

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

Times count from the start of `sortie run`, with `--rendezvous=tailcat`. The 30 s between readable files and the address are the agent's.

Errors name the stage: `Cloud Agent machine is not ready yet` with `NO_VM_CONNECTION_INFO_YET`, then `Cloud Agent machine is gone` with `MACHINE_NOT_PROVISIONED`, although the VM had yet to start. For a moment after the launch the answer can also be `Background composer not found.` or `pod not found in backgroundComposerPod kv`. All are 404 with the Connect code `not_found`, so asking again helps. After that, `File not found` with `machineFileReason=FILE_NOT_FOUND` means the VM runs and the bootstrap has not.

### Idle VM

After pausing a shell VM (`PauseBackgroundComposer`) for 25 min, `/proc/uptime` advanced 775 s in 1,511 s (~13 min idle before suspension if suspended once). `GetMachine` + file read woke it (read 3.3 s, files intact, SSH up 20 s later, agent still `FINISHED`/`IDLE`, no turn). The next test shows that the read alone wakes a VM. Subsequent `WakeBackgroundComposer` returned `signaled: true` with no visible effect. (An earlier run was excluded after an unknown Sortie process sent a follow-up at 6 min.)

Four disposable agents, 2026-12-25, answered `OK` and ended their turn. From then on each VM got one kind of call for 40 min, and `/proc/uptime` was compared with the clock at the end. A suspended VM's uptime stands still.

| Call | Clock | Uptime grew by | Suspended |
|---|---:|---:|---|
| none | 2,403 s | 919 s | yes, after about 15 min |
| `GetMachine` every 60 s | 2,441 s | 905 s | yes, after about 15 min |
| `ReadMachineTextFile` every 60 s | 2,443 s | 2,442 s | no |
| `ReadMachineTextFile` every 300 s | 2,410 s | 2,410 s | no |

File reads keep an idle VM awake and `GetMachine` does not. A file read also woke the two suspended VMs, in 1.8 and 1.9 s, the first without any `GetMachine` call. No agent started a turn. One VM per variant.

A 4-hour run later on 2026-12-25 (`run-251312`, 8 disposable shell VMs, all removed) tested 5- and 10-minute reads, a running workload (`go clean -cache && go build ./... && go test` plus a `curl` check every 60 s), an offline gap, and no reads. Each VM logged wall clock and `/proc/uptime` locally every 5 s.

| VM | Keepalive | Uptime at end | Gaps > 10 s | Work cycles | Result |
|---|---|---:|---|---:|---|
| `work-5m-a` | read every 5 min | 14,448 s | none (2,883 lines) | 46 | awake 4 h |
| `work-5m-b` | read every 5 min | 14,448 s | none (2,883 lines) | 47 | awake 4 h |
| `idle-5m` | read every 5 min (idle) | 14,443 s | none (2,883 lines) | 0 | awake 4 h |
| `work-10m` | read every 10 min | 14,450 s | none (2,883 lines) | 46 | awake 4 h |
| `hold` | agent foreground hold | 14,464 s | none (2,881 lines) | 46 | awake 4 h |
| `bg` | agent background `wait.sh` | 14,497 s | none (2,893 lines) | 47 | awake 4 h |
| `offline` | reads paused at 90.9 min, resumed at 151.0 min | 11,461 s | 2,991 s at 6,051 s uptime | 37 | paused ~10 min after last read; resumed with state intact (`dmono` 5.1 s) |
| `work-none` | none (local work + `/proc/uptime` read every 5 s) | 925 s | 13,526 s at 915 s uptime | 3 | paused 14.9 min after start; resumed on final read (`dmono` 5.2 s) |

First read after pause succeeded on attempt 1: `offline` returned `200` in 3.3 s (SSH back in 7.3 s), and `work-none` in 3.0 s (SSH back in 11.2 s). Every working VM logged `rc=1` from an unrelated `internal/remote` test failure (`profile_k0s_stop_test.go:142`) while `net=0` succeeded. Not measured: runs over 4 hours and intervals over 10 minutes.

**From inside the VM.** The read counts because it is a call to Grok's API. Local work, outbound `curl`, and reading `/proc/uptime` on the VM make no such call; `work-none` paused 14.9 min after start. The API needs the Grok login, which must not be on a VM: any process there could read it, and it covers the whole account. The tokens Grok itself puts on the VM [are refused](grok-token-usage.md) by the API. What works from inside today is the agent's [wait command](grok-hold-prompt.md#holding-the-vm) (for 1.6 model steps an hour) or a background `wait.sh` left running by the agent (`bg`, awake 4 h).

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

- **Slow `boot` launches:** later that day, 7 of 39 default launches took 39 to 49 s. Sortie took `pod not found in backgroundComposerPod kv` for a refusal and stopped announcing the launch, so the boot terminal waited in vain and the agent started SSH. The answer was logged in one of them, and two more had no boot note. The other four were not inspected. Since the fix, 40 of 40 launches 2 s apart took 15.1 to 24.3 s (median 16.7 s), two of which got that answer.
- **Address:** across the 5 `tailcat` launches, the log held the address 0.0, 1.6, 1.9, 2.2, and 12.5 s before the report arrived (last lost its 1st report). 4 launches with vs 4 without took 23–85 s vs 24–46 s (agent-dominated; slowest had 1 refusal).
- **Refusals:** all 40 default-boot agents ran the wait and held >3 min. Pre-snapshot launch fell back to agent SSH (43.4 s). One agent instructed via `--message` declined at ~90 s; SSH stayed up and `status`/`keepalive` warned.
- **Recovery:** 3 launchers `SIGKILL`ed after agent start: `sortie recover` connected 41 s after kill #1, in 6 s when started 106 s after kill #2, and 34 s after kill #3 (`bench`: SSH worked, no profile ran, journal stayed `setup`).
- **Stream:** after turn end, `ls --watch` updated in 1.3 s and `keepalive` reopened within 9 s (1 follow-up).
- **Untested live (unit-tested):** real timeout stage, >1,000-agent list, server-refused stream.

[Protobuf definitions](grok-protobuf-api.md) · [Grok dashboard API](grok-dashboard-api.md) · [What a Grok launch leaves to the agent](grok-launch-determinism.md) · [Grok backend](../backend/grok.md) · [Documentation](../README.md)
