# Grok sidebar and machine API

2026-12-25, grok CLI 2.0.25. Undocumented RPCs behind grok TUI cloud-agent sidebar, same-service VM file RPCs, and [Sortie usage](#what-sortie-uses). Unstable routes.

## Findings

- **Live status:** `StreamBackgroundComposerUpdates` sends snapshot + live events, cursor-resumable.
- **Files w/o SSH:** `ReadMachineTextFile`, `ListMachineDirectory`, `WriteMachineTextFile` work w/ Sortie login pre-tailcat.
- **SSH address file:** reading `/tmp/tc.log` returned address 4.3 s before Sortie's rendezvous report.
- **Paging:** `nextPageToken` pages >1,000 agents.
- **File-read keepalive:** Grok suspends idle VMs ~15 min; 5/10-min reads kept VMs awake 4 h w/o agent turn, 1 read wakes suspended VM ([idle VM](#idle-vm)).

## Method

1. `grok --debug --debug-file FILE` logged TUI paths, durations, sizes.
2. Split `~/.grok/runtime/HASH/host-dist/bin/xai-grok-agent-host.cjs` (3,427 modules; 59 in `cloud-session-host`) for protobuf names/field nums/types.
3. Read service def from `cursor-worker/380.index.js` (308 methods; daemon keeps 30; [all services](grok-protobuf-api.md)).
4. Called Connect JSON RPCs w/ `cursor::session` (`backend.rpc`): reads on account agents; writes/pauses only on 2 disposable shell VMs (removed); skipped `Admin*` & token-returning methods except `GetMachine` (tokens unprinted/unused). Later tests used more disposable VMs below.

CLI 2.0.15 has same 3 RPCs (sidebar newer than API).

## How the sidebar gets its rows

```text
TUI (Rust) -- agent.v1.AgentHostService/WatchSessions --> daemon (Node, ~/.grok/agent-host/daemon-PID.sock)
daemon -- aiserver.v1.BackgroundComposerService/StreamBackgroundComposerUpdates --> api2.cursor.sh
```

TUI also calls `ListBackgroundComposers` & `ListProjectSubtrees` at startup. Daemon runs only while grok runs → Sortie calls backend directly. Sidebar defaults open ≥140 cols; `Ctrl+B` toggles, `[ui] sidebar_default_open = false` closes.

|Row|Source|
|---|---|
|Title|`name`|
|Age|`lastMessageActivityAtMs` → `updatedAtMs` → `createdAtMs`|
|Awaiting input|`hasPendingInteraction`|
|Running|`workflowStatus` ∈ `RUNNING`, `WAITING_FOR_BACKGROUND_WORK`, `NOT_YET_STARTED`|
|Idle|other; `ERROR` also marks last turn failed|

Daemon hides killed agents, subagents, side chats, other team members' agents, some internal sources. Projects have own list.

## Update stream

`POST /aiserver.v1.BackgroundComposerService/StreamBackgroundComposerUpdates`: Connect server stream (`Content-Type: application/connect+json`), 5-byte frame prefix (1 flag byte + BE uint32 length; flag `2` = final).

```json
{"snapshotN": 100, "snapshotIncludeArchived": true, "resumeCursor": "v1:1798142186741-0"}
```

Omit `resumeCursor` for initial snapshot. Responses: `snapshot` (`list`: `ListBackgroundComposersResponse`, `resumeCursor`), `event` (`event`, `resumeCursor`), `heartbeat` (`resumeCursor`).

Event fields: `bcId` (agent ID); `kind` (`BACKGROUND_COMPOSER_UPDATE_KIND_` + `CREATED`, `STATUS_CHANGED`, `ARCHIVED`, `UNARCHIVED`, `METADATA_CHANGED`, `DELETED`, `UNREAD_CHANGED`, `MACHINE_PRESSURE_CHANGED`, +8 others); `workflowStatus` (`CLOUD_AGENT_WORKFLOW_STATUS_` + `RUNNING`, `IDLE`, `ERROR`, `ARCHIVED`, `EXPIRED`, `NOT_YET_STARTED`, `WAITING_FOR_BACKGROUND_WORK`); `isArchived`, `hasPendingInteraction`, `updatedAtMs`, `lastMessageActivityAtMs`, `source` (as in list); `machinePressure` (`NONE`/`HIGH`, unseen live).

100 s test: 100-agent snapshot (101 KB) @ 1.4 s, 10 s heartbeats, 87 live deletions; reconnect w/ cursor replayed missed events immediately w/o snapshot. 2nd test: 4 events 0.15–1.2 s (median 0.2 s) post-`updatedAtMs`. `snapshotN: 1` → 1.4 KB.

Daemon: 90 s silence = dead, 1–30 s full-jitter backoff, 3 failures → 30–90 s list poll (drops cursor). Events matching resumed cursor = dupes.

## Agent list

`ListBackgroundComposers` paging: `usePageTokens: true` → `pageToken` from `nextPageToken` (0 repeats in 40); `lastMessageActivityAtMsOffset` → `nextPageOffset` (repeats boundary agent). `archivedFilter: "ARCHIVED_FILTER_EXCLUDE_ARCHIVED"` honored; `bcId` + `n: 1` reads 1 agent.

## VM files

|RPC|Req|Resp|
|---|---|---|
|`ListMachineDirectory`|`bcId`, `path`, `includeHidden`|`entries`: `name`, `path`, `type`, `sizeBytes`, `modifiedAtUnixMs`|
|`ReadMachineTextFile`|`bcId`, `path`|`content`|
|`WriteMachineTextFile`|`bcId`, `path`, `content`|empty|
|`ReadMachineBinaryFile`|`bcId`, `path`|`content` (bytes; uncalled)|
|`ExportMachineFile`|`bcId`, `path`|stream (uncalled)|

Runs as VM ordinary user (UID 1000, Sortie SSH user). Absolute paths required; anyone w/ Grok login reads what UID 1000 can (incl. agent daemon tokens in `/proc`).

- `/tmp`, `/workspace` R/W ok (mode `0644`); 64 KB / 2 MB: 1.4 s / 2.6 s each way.
- Missing parent / `~/`: 404 `Directory not found`; relative / `/etc` / `/run`: 403 `Permission denied`; `/proc/{meminfo,loadavg,uptime}` readable.
- Latency: ~0.85 s new conn, ~0.4 s open, occasional 1–3.5 s.

### Startup

Times from `sortie run` (`--rendezvous=tailcat`; 30 s gap = agent time):

|Event|VM 1|VM 2|
|---|---:|---:|
|Agent recorded|4.5 s|3.3 s|
|`GetMachine`|8.3 s||
|Files readable|10.7 s|10.6 s|
|Address readable in `/tmp/tc.log`||40.1 s|
|Sortie receives addr||44.4 s|
|`sortie run` returns|29.2 s|47.9 s|

Transient boot 404 (`not_found`): `NO_VM_CONNECTION_INFO_YET`, `MACHINE_NOT_PROVISIONED`, `Background composer not found.`, `pod not found in backgroundComposerPod kv`; `FILE_NOT_FOUND` = VM up pre-bootstrap.

### Idle VM

`PauseBackgroundComposer` 25 min → `/proc/uptime` +775 s in 1,511 s (~13 min idle pre-suspend). `GetMachine` + file read woke it (3.3 s read, files intact, SSH +20 s, agent `FINISHED`/`IDLE`, no turn); later `WakeBackgroundComposer` returned `signaled: true`, no visible effect. (Earlier run excluded: unknown Sortie sent follow-up @ 6 min.)

4 disposable agents (2026-12-25) replied `OK`, ended turn, 1 call type for 40 min (uptime freezes on suspend; 1 VM/variant):

|Call|Clock|Uptime Δ|Suspended|
|---|---:|---:|---|
|none|2,403 s|919 s|yes (~15m)|
|`GetMachine` / 60s|2,441 s|905 s|yes (~15m)|
|`ReadMachineTextFile` / 60s|2,443 s|2,442 s|no|
|`ReadMachineTextFile` / 300s|2,410 s|2,410 s|no|

Reads kept VMs awake (`GetMachine` didn't) & woke both suspended VMs in 1.8–1.9 s w/o `GetMachine`/turn.

4 h run (`run-251312`, 2026-12-25, 8 disposable shell VMs, removed): 5/10m reads, work (`go clean -cache && go build ./... && go test` + 60 s `curl`), offline gap, none; logged clock + `/proc/uptime` / 5 s:

|VM|Keepalive|End uptime|Gaps >10s|Cycles|Result|
|---|---|---:|---|---:|---|
|`work-5m-a`|read / 5m|14,448 s|0 (2,883 lines)|46|awake 4h|
|`work-5m-b`|read / 5m|14,448 s|0 (2,883 lines)|47|awake 4h|
|`idle-5m`|read / 5m (idle)|14,443 s|0 (2,883 lines)|0|awake 4h|
|`work-10m`|read / 10m|14,450 s|0 (2,883 lines)|46|awake 4h|
|`hold`|agent fg hold|14,464 s|0 (2,881 lines)|46|awake 4h|
|`bg`|agent bg `wait.sh`|14,497 s|0 (2,893 lines)|47|awake 4h|
|`offline`|reads paused 90.9–151.0m|11,461 s|2,991s @ 6,051s|37|paused ~10m post-read; resumed intact (`dmono` 5.1s)|
|`work-none`|none (work + 5s uptime)|925 s|13,526s @ 915s|3|paused 14.9m; resumed final read (`dmono` 5.2s)|

1st post-pause read succeeded attempt 1: `offline` 200 in 3.3 s (SSH 7.3 s), `work-none` 3.0 s (SSH 11.2 s). Working VMs logged `rc=1` (unrelated `profile_k0s_stop_test.go:142`), `net=0` passed. Untested: >4 h, >10 m intervals.

**In-VM:** only Grok API resets idle suspend (local work, `curl`, local `/proc/uptime` don't; `work-none` paused 14.9 m). Don't put Grok login on VMs; VM tokens [refused](grok-token-usage.md). In-VM options: agent [wait cmd](grok-hold-prompt.md#holding-the-vm) (1.6 steps/h) or agent-started bg `wait.sh` (`bg`, awake 4 h).

### GitHub login

2026-12-31. What replaces the hour-long GitHub token in the VM's `~/.gitconfig` and `~/.config/gh/hosts.yml`, by file time and `git ls-remote` on the VM (1 trial per row unless noted):

|Trigger|Login|Result|
|---|---|---|
|None|58–59 min old|Refused by GitHub (2 VMs)|
|`RefreshGithubAccessTokenInBackgroundComposer`|7 min old|400 `Not implemented` (2 calls)|
|`WakeBackgroundComposer` (`FOLLOWUP_COMPOSE`)|expired|`signaled: true`, unchanged after 60 s|
|`GetMachine`, `StreamConversation` (`PREWARM`, `LIVE`), as when a client opens the agent|expired|unchanged after 50 s|
|Follow-up, turn left to answer|11 min old|unchanged|
|Follow-up, `PauseBackgroundComposer` once the file changed|expired|replaced 3–5 s after the follow-up; accepted by GitHub|
|`sortie exec --git-login` (another VM)|expired|renewed, then ran `git ls-remote`: 13 s with connecting; next `git-login`: `valid`, 4 s|

The repo was private. On a public one, `git ls-remote` succeeds with a refused login (git 2.43.0 asks without it first), so `git-login` also tries `git push --dry-run`, which GitHub answers with `Authentication failed`. `http.proactiveAuth` would do it too, but needs git 2.46. The 13 s and 4 s were measured before that push was added.

Cost of the last two: `sortie usage` (`source=conversation`) was unchanged right after and 2 min later, so neither the follow-up nor a model step entered the conversation. Whether Grok bills the cut-off model request is unknown; that needs `CURSOR_API_KEY`. A turn left to answer read the whole conversation again (47,714 tokens on a long one).

## Other calls

|RPC|Result w/ Sortie login|
|---|---|
|`GetMachine`|pod ID, cluster, PTY token, port tokens 6080 & 26054–26058, cap flags (terminal/desktop/ports/file writes); `portTokenPorts` asks more; CLI has no client/host → untried|
|`GetBackgroundComposerInfo`|`usedEnvironmentBuild.bootInfo` (build ID, created, `resolution`), `startupWarnings`, `startError`, `permanentError` (absent healthy; set on [failed starts](grok-protobuf-api.md#starts-that-fail))|
|`GetEnvironmentActiveBuild`|active boot build by `environmentPublicId`|
|`GetTurnSummaryBackgroundComposer`|short last-turn text|
|`ListPendingFollowups`|undelivered follow-ups (empty)|
|`PauseBackgroundComposer`|ends turn; `FINISHED`/`IDLE` 5 s later|
|`GetCloudAgentRunForDashboard`|created, trigger, repo, status (no tokens)|
|`GetMachineResourceUsage`|403 `Machine resources are not enabled for this agent`|
|`GetBackgroundComposerVmUsage`|401 `This endpoint is only available to developers`|
|`ListDetailedBackgroundComposers`|400 `requires a recognized client version`|
|`GetBackgroundComposerTimings`|200 empty|
|`AttachBackgroundComposerLogs`|[boot events](grok-protobuf-api.md#boot-events) of 1 VM|
|`RefreshGithubAccessTokenInBackgroundComposer`|400 `Not implemented`|

`StartBackgroundComposerFromSnapshot` unused fields: `name` (50), `run_env_vars` (111), `agent_env_vars` (156), `requested_environment_build_id` (116; unknown ID refused; others untried). `devcontainer_starting_point.environment_json_override` overrides env [for 1 launch](grok-protobuf-api.md#starts-that-fail). [Secrets rule](../../AGENTS.md) excludes secrets from all of these & `WriteMachineTextFile`.

## What Sortie uses

In `internal/backend` (stream commands in `internal/cli/{cmds,workload}.go`):

|Use|How|Fallback|Code|
|---|---|---|---|
|VM address|Read `/tmp/sortie-tailcat-TOPIC.current/tc.log` / 2s (10s >3m) beside [rendezvous](../rendezvous/README.md#what-the-channel-controls); first wins; `sortie recover ID` same for [interrupted launch](../recovery.md#first-steps)|Rendezvous alone|`grok_machine.go`, `grok_launch_watch.go`|
|Status stream|Launch, `ls --watch`, `keepalive` each follow 1 stream covering all agents; `keepalive` waits 5s post-turn (`rm` ends turn too), reopens ≤1/min|Polls: between addr reads, /5s, `--interval`|`grok_feed.go`|
|Stuck launch|Error appends log stage + [boot events](grok-protobuf-api.md#boot-events)|Agent status + last msg|`readBootLog`, `bootTrouble`|
|Setup ran?|Turn ends w/o addr → check `/tmp/sortie-tailcat-TOPIC.lock` (bootstrap opens 1st); missing = [declined](../backend/grok.md#if-ssh-setup-stops)|Reply wording|`setupNeverRan`|
|All agents|`listGrokAgents` follows `nextPageToken` ≤50×1,000|`ls` partial; `doctor`/`recover --scan` refuse|`grok_agents.go`|
|Keep/wake VM|`keepalive --no-turn` reads `/proc/uptime` /5m; `ssh`/`exec`/explicit SSH read once on 1st conn fail|`keepalive` follow-ups|`Wake` (`grok_machine.go`)|
|[GitHub login](#github-login)|`git-login`, `exec`/`keepalive`/`service --git-login`: follow-up if GitHub refuses the VM's login, then `PauseBackgroundComposer`|None: error|`RenewGitLogin` (`grok.go`), `git_login.go`|
|Announce `boot`|Write listener addr to `/tmp/TOPIC.listener` for [boot terminal](../rendezvous/boot.md#bootstrap)|Agent starts SSH|`grok_boot.go`|

### Trials

2026-12-25, shell VMs (1 repo, 1.3 s apart unless noted, removed); times from `sortie run`:

|Launch|VMs|Ready|
|---|---:|---|
|`--rendezvous=tailcat` before|5|36.2–108.8 s|
|`--rendezvous=boot` 0.36.0 tailcat gate|5|16.9, 18.1, 18.2, 18.3, 23.5 s|
|`--rendezvous=boot` file|5|14.2, 14.2, 14.3, 14.8, 16.7 s|
|Same default, 1.5 s apart|40|14.0–20.8 s, median 17.0 s|

- **Slow `boot`:** 7/39 default took 39–49 s (Sortie misread `pod not found in backgroundComposerPod kv` as refusal → agent fallback; logged 1, no boot note 2, uninspected 4). Post-fix: 40/40 (2 s apart) 15.1–24.3 s (median 16.7 s), incl. 2 hitting that error.
- **Address:** 5 `tailcat` launches: log had addr 0.0, 1.6, 1.9, 2.2, 12.5 s before report (last lost 1st report). 4 w/ vs 4 w/o: 23–85 s vs 24–46 s (agent-dominated; slowest 1 refusal).
- **Refusals:** 40/40 default-boot ran wait & held >3 min. Pre-snapshot fell back to agent SSH (43.4 s). 1 `--message` agent declined ~90 s; SSH stayed up, `status`/`keepalive` warned.
- **Recovery:** 3 launchers `SIGKILL`ed post-start: `sortie recover` connected 41 s post-kill #1, 6 s (started 106 s post-kill #2), 34 s post-kill #3 (`bench`: SSH ok, no profile ran, journal `setup`).
- **Stream:** post-turn-end, `ls --watch` updated 1.3 s, `keepalive` reopened ≤9 s (1 follow-up).
- **Untested live (unit-tested):** real timeout stage, >1,000-agent list, server-refused stream.

[Protobuf](grok-protobuf-api.md) · [Dashboard API](grok-dashboard-api.md) · [Launch determinism](grok-launch-determinism.md) · [Grok backend](../backend/grok.md) · [Docs](../README.md)
