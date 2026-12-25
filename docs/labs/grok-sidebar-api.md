# Grok sidebar and machine API

Studied 2026-12-25 with grok CLI 2.0.25. The sidebar of the grok TUI lists cloud agents, so every Sortie VM appears there. This page records the RPCs behind it, the others in the same service that reach a VM, and [what Sortie uses](#what-sortie-uses). The routes are undocumented and may change without notice.

## Findings

- **Live status.** `StreamBackgroundComposerUpdates` sends a list of agents, then each change as it happens. A cursor resumes it after a disconnect.
- **Files without SSH.** `ReadMachineTextFile`, `ListMachineDirectory` and `WriteMachineTextFile` work on a running VM with the login Sortie already uses. They answered before tailcat was up.
- **The SSH address is one of those files.** Reading `/tmp/tc.log` gave the address 4.3 s before Sortie's own report arrived.
- **Paging works.** Page tokens reach past the 1,000 agents of one request.

## Method

1. Started `grok --debug --debug-file FILE`, which logs the path, duration and size of each backend call the TUI makes itself.
2. Split `~/.grok/runtime/HASH/host-dist/bin/xai-grok-agent-host.cjs`, the JavaScript daemon the CLI unpacks, into its 3,427 modules and read the 59 of `cloud-session-host`. Its protobuf classes carry names, field numbers and types.
3. Read the complete service definition from `cursor-worker/380.index.js` beside it: 308 methods, of which the daemon bundle keeps 25.
4. Called the RPCs with Connect JSON and the `cursor::session` login, as `backend.rpc` does. Reads covered the account's own agents. Writes and pauses went only to two disposable shell VMs, since removed. Methods named `Admin*` or returning GitHub, share-link or agent-store tokens were not called.

CLI 2.0.15 contains the same three RPCs. The sidebar is newer than the API.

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

In a 100 s test, the snapshot of 100 agents (101 KB) arrived after 1.4 s and heartbeats every 10 s. Another process was removing VMs: 87 events followed. Reconnecting with the last cursor sent the events missed in between at once, without a snapshot. In a second test, four events arrived 0.15 to 1.2 s (median 0.2 s) after their `updatedAtMs`. `snapshotN: 1` cuts the first message to 1.4 KB.

The daemon treats 90 s of silence as a dead stream. It reconnects with delays of 1 to 30 s and full jitter, polls the list every 30 to 90 s after three failures, and drops the cursor when it does. An event whose cursor equals the resumed one is a repeat.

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

Errors name the stage: `Cloud Agent machine is not ready yet` with `NO_VM_CONNECTION_INFO_YET`, then `Cloud Agent machine is gone` with `MACHINE_NOT_PROVISIONED`, although the VM had yet to start. After that, `File not found` with `machineFileReason=FILE_NOT_FOUND` means the VM runs and the bootstrap has not.

### Idle VM

One shell VM's turn was ended with `PauseBackgroundComposer` and the VM left alone for 25 minutes. Its clock (`/proc/uptime`) advanced 775 s in 1,511 s, so Grok had suspended it, about 13 minutes after the turn ended if it stopped only once.

`GetMachine` and then a file read woke it. The read took 3.3 s, files were intact and SSH worked 20 s later. The agent stayed `FINISHED` and `IDLE`, so no turn ran. Which of the two calls woke the VM was not separated. `WakeBackgroundComposer`, called after them, answered `signaled: true` with no visible effect.

An earlier run is not counted: a follow-up reopened the turn after 6 minutes, from an unknown Sortie process.

## Other calls

| RPC | Result with Sortie's login |
|---|---|
| `GetMachine` | pod ID, cluster, a PTY token, tokens for ports 6080 and 26054 to 26058, and which of terminal, desktop, ports and file writes are available. `portTokenPorts` asks for more ports. The CLI holds no client for the PTY or ports and no host name for them, so neither was tried |
| `GetBackgroundComposerInfo` | also returns `usedEnvironmentBuild.bootInfo` (build ID, creation time, `resolution`), `startupWarnings`, `startError` and `permanentError`. The last three were absent on a healthy VM |
| `GetEnvironmentActiveBuild` | the build new VMs boot, by `environmentPublicId` |
| `GetTurnSummaryBackgroundComposer` | a short text on the last turn |
| `ListPendingFollowups` | follow-ups not yet delivered. Empty here |
| `PauseBackgroundComposer` | ends the turn. The agent read `FINISHED` and `IDLE` 5 s later |
| `GetCloudAgentRunForDashboard` | creation time, trigger, repository and status. No token counts |
| `GetMachineResourceUsage` | 403, `Machine resources are not enabled for this agent` |
| `GetBackgroundComposerVmUsage` | 401, `This endpoint is only available to developers` |
| `ListDetailedBackgroundComposers` | 400, `requires a recognized client version` |
| `GetBackgroundComposerTimings` | 200, empty |

`StartBackgroundComposerFromSnapshot` has fields Sortie does not send: `name` (50), `run_env_vars` (111), `agent_env_vars` (156) and `requested_environment_build_id` (116). None were tried. The [secrets rule](../../AGENTS.md) keeps secrets out of all of them and out of `WriteMachineTextFile`.

## What Sortie uses

| Use | How | Without the API | Code |
|---|---|---|---|
| Address from the VM | A launch reads `/tmp/sortie-tailcat-TOPIC.current/tc.log` every 2 s, and every 10 s after 3 minutes, beside the [rendezvous](../rendezvous/README.md#what-the-channel-controls). The first address wins. `sortie recover ID` does the same for an [interrupted launch](../recovery.md#first-steps) | The rendezvous alone | `grok_machine.go`, `grok_launch_watch.go` |
| Status stream | A launch, `ls --watch` and `keepalive` each follow one stream for all agents. `keepalive` waits 5 s after a turn ends, since `rm` ends it too, and reopens an agent's turn at most once a minute | Polls: between address reads, every 5 s and at each `--interval` | `grok_feed.go` |
| Why a launch is stuck | The error ends with the stage the log or its absence shows | The agent's status and last message | `readBootLog` |
| Whether the agent ran the setup | Once its turn ends without an address, a launch reads `/tmp/sortie-tailcat-TOPIC.lock`, which the bootstrap opens first. If it is missing, the agent [declined](../backend/grok.md#if-ssh-setup-stops) | The wording of its reply | `setupNeverRan` |
| Every agent | `listGrokAgents` follows `nextPageToken` for up to 50 pages of 1,000 | `ls` keeps a partial list, `doctor` and `recover --scan` refuse it | `grok_agents.go` |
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

- **Address.** In the five `tailcat` launches the log had the address 0.0, 1.6, 1.9, 2.2 and 12.5 s before the VM's report arrived. The first report of the last one was lost. Four launches with the change and four without, run together, took 23 to 85 s and 24 to 46 s. The agents decide that time, and the slowest had declined once.
- **Refusals.** All 40 agents of the last row ran the wait command and still held their VM three minutes after the launch. The launch before the snapshot existed started SSH through its agent and took 43.4 s. One agent was told with `--message` to decline: it did after about 90 s, SSH went on working and `status` and `keepalive` warned.
- **Recovery.** Three launchers were killed with `SIGKILL` once their agent had started. `sortie recover` connected 41 s after the first kill. For the second, started 106 s after the kill, it took 6 s. The third was a `bench` launch: `recover` had connected 34 s after the kill, SSH worked, no profile ran and the session stayed in the journal as `setup`.
- **Stream.** After a turn ended, `ls --watch` showed it 1.3 s later and `keepalive` had it running again within 9 s, with one follow-up.
- **Not tried live.** The stage in a real timeout, a list above 1,000 agents and a stream that Grok refuses. Tests cover them.

[Grok dashboard API](grok-dashboard-api.md) · [What a Grok launch leaves to the agent](grok-launch-determinism.md) · [Grok backend](../backend/grok.md) · [Documentation](../README.md)
