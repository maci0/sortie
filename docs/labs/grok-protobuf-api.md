# Protobuf definitions in the Grok CLI

Extracted 2026-12-25 from grok CLI 2.0.25 & 2.0.15: services, messages, method, confidence, [Sortie uses](#what-sortie-could-use). Undocumented; may change without notice.

## Findings

- **Coverage:** 190 `.proto` files (39 services, 2,215 methods, 8,189 messages, 1,018 enums) compile with `protoc`; +81 Rust-only messages ([partly typed](#rust-only-messages)).
- **Boot events:** `AttachBackgroundComposerLogs` streams boot steps, timings, env exit codes, VM status/failure reasons (quoted by Sortie when launch gets no address).
- **Launch answer:** `StartBackgroundComposerFromSnapshotResponse.initial_action_not_started` (7), new in 2.0.25; unset in 8/8 accepted starts.
- **Per-launch env:** `environment_json_override` replaces env for one launch; booted SSH in [trial](#an-environment-in-the-launch-request) without prepared snapshot (unused by Sortie).
- **Agentless VM:** `CreateBackgroundComposerPod` returns pod ID, no prompt (untried).

## Method

1. **JS:** unpacked `host-dist/bin/xai-grok-agent-host.cjs` & `cursor-worker/*.index.js` under `~/.grok/runtime/HASH/`; sliced protobuf classes (names, field numbers, types, original paths) & service defs; dumped JSON offline in Node (no network/`HOME`).
2. **Union:** merged 2.0.25 daemon, 2.0.15 daemon, worker (identical in both) by field; 0 contradictions.
3. **Rust:** stripped binary (no descriptors); traced field-number decode branches across all 3,300 decode fns via error strings for message/field names.
4. **`.proto`:** emitted per original path (12 guessed paths for out-of-module services marked in comments).

Checks: compiled descriptors vs extraction = 0 diffs (messages/enums/services); 0 missing bundle-referenced messages/methods (pass 1 missed 30 methods stored as separate constants in 2.0.25); 1,144 messages in both Rust & JS (1,133 exact field-number/name matches; 3 name collisions with unrelated messages; 8 have extra Rust field numbers, unchecked individually); Sortie's `bc_id` (22) matches.

Output: [`grok-protobuf/`](grok-protobuf/README.md). Scripts live off-repo in `~/.cache/grok-re/protos` on extraction host (with rerun README).

## Checking for changes

Run after `grok` CLI update (new `~/.grok/runtime/HASH`) or periodically when working on the Grok backend. Scripts in `~/.cache/grok-re/protos` need `bun`, `node`, `bwrap`, `protoc`, `uv` (`bun install` once).

1. **JS:** `./run.sh ~/.grok/runtime/HASH out-VERSION` (slices & runs offline via `bwrap`, no `HOME`/network); `python3 merge.py out-VERSION ~/.grok/runtime/HASH` (last line must report `0` missing names).
2. **Union/gen:** prepend `out-VERSION` in `union.py`, run `python3 union.py && python3 gen.py`, compile `proto/` with `protoc`.
3. **Rust:** `push.pkl` stores 2.0.25 `DecodeError::push` addr; `rustonly.py` hardcodes 2.0.25 helper addrs. Re-find `DecodeError::push` by disassembling a fn using a message name (e.g. `ForgetRequest`) via `xref.py`; run `all.py`, `cmp.py`, `rustonly.py`, `genrust.py` with `uv run --no-project --with numpy,capstone`.
4. **Diff/update:** diff `proto/` & `proto-rust/` vs [`grok-protobuf/`](grok-protobuf/README.md) (esp. `BackgroundComposerService`, `StartBackgroundComposerFromSnapshot*`, `GetBackgroundComposerInfo*`, `AttachBackgroundComposerLogs*`). Copy into `docs/labs/grok-protobuf/{javascript,rust}/`, recompile per `grok-protobuf/README.md`, update this doc, append `docs/provenance.md` row if Sortie changes.

Tree-shaken absences ≠ server removal (e.g. `WakeBackgroundComposer` still works).

## Services

`aiserver.v1.DashboardService` (1,278: accounts/teams/billing/keys/plugins, [routes](grok-dashboard-api.md)); `aiserver.v1.BackgroundComposerService` (314: cloud agents/VMs, [below](#cloud-agent-methods)); `aiserver.v1.AiService` (207: models/completion/web search); `agent.v1.AgentHostService` (86: local TUI daemon); `grok.agenthost.v1.GrokAgentHostService` (63: daemon workflows/settings); `agent.v1.ControlService` (34: in-VM daemon: cmds/files/artifacts/env); `scmapi.v0.ScmService` (30: repos); `aiserver.v1.AgentStoreService` (28: shared agent files); `agent.v1.AgentService` (20: agent runs); `aiserver.v1.RepositoryService` (19: code index); `aiserver.v1.RemoteAgentHostPresenceService` (17: local daemon remote control); `aiserver.v1.ChatService` (14: chat); 9 each: `aiserver.v1.{AnalyticsService,McpToolService,FileSyncService,UploadService}`, `agent.v1.LifecycleService` (claim/renew/reset worker); 7 each: `aiserver.v1.{HealthService,InferenceService}`; 6 each: `aiserver.v1.{CmdKService,GitIndexService}`; 4 each: `aiserver.v1.MetricsService`, `agent.v1.AgentHostSurfaceTestHooks`; 3 each: `agent.v1.{AgentHostMemoryService,PrivateWorkerBridgeExternalService}`, `aiserver.v1.ServerConfigService`; 2 each: `aiserver.v1.PrivateInferenceService`, `agent.v1.{AgentHostNetworkService,PrivateWorkerApiService,ExecService}`; 1 each: `aiserver.v1.{BidiService,ReplayChatService}`, `agent.v1.AgentHostDebugShellHooks`, + 6 `aiserver.v1` telemetry services.

RPC types: 2,076 unary, 122 server-stream, 1 client-stream, 16 bidi.

### Services only in Rust

`grok.memory.v1.MemoryService` (25: all reqs + 7 resps by name; 18 resps untied); `aiserver.v1.AutomationsService` (9: names); `xai.explorer.v1.Agent` (4: 2 resps); `aiserver.v1.VmDaemonService` (3: names; CLI calls `127.0.0.1`); `aiserver.v1.SCMService` (1: `BatchGetPullRequests`, both msgs in JS).

## Rust-only messages

`grok.memory.v1` (47: memory notes/files, export bundles, 24 h token budget); `agent.v1` (19: approval prompts, `KillTask*`, `ModelCallUsageUpdate`: input/output/cache read/cache write/reasoning tokens, [counters](grok-token-usage.md)); `aiserver.v1` (7: refused remote-control reasons, sandbox settings); unknown (6: hook runs); `xai.explorer.v1` (2: worktrees).

Binary conflates `int32`/`uint32`/enum and `int64`/`uint64` (comment-marked), drops enum value names & most `oneof` variant names. +8 public defs (OpenTelemetry, SPIFFE, `google.rpc`, `google.protobuf`).

## Changes from 2.0.15 to 2.0.25

Daemon: +146 msgs, +161 fields, +45 methods; tree-shaken: -1,139 msgs, -425 methods, -15 services.

- `StartBackgroundComposerFromSnapshotResponse.initial_action_not_started` (7): [below](#what-sortie-could-use).
- `StartBackgroundComposerFromSnapshotRequest` 157–159 (`promo_campaign_attribution`, `routed_project_root_ids`, `user_picked_model`): unused by Sortie.
- `GetBackgroundComposerInfoRequest.adopt_watch` (7): unknown.
- `AgentHostMemoryService`, `AgentHostNetworkService`, `ListLlmGatewayAvailableModels`, `PushAgentHostSurfaceTeamSettings`, `ForgetCredentialHelperTokens`: local daemon only.
- Other additions: mostly orgs, custom roles, bots.

## Boot events

`POST /aiserver.v1.BackgroundComposerService/AttachBackgroundComposerLogs` (`{"bcId":"bc-..."}`): Connect server stream framed like [update stream](grok-sidebar-api.md#update-stream); replays all events since VM creation (~1.2 s replay, 1 s silence = end) then stays open. `lastEventId`/`lastSetupEventId` resume fields untried.

Fields: `event.event` (`anyrun.v1.PodEvent`: step start/end, install/start output & exit codes, image pulls, snapshots, `error`); `event.waterfallUpdate` (same steps as tree); `updatedStatus` (`creating`, `running`, `failed` [reason, details, 22 codes e.g. `NO_CAPACITY`, `SNAPSHOT_RESTORE_FAILED`, `POD_HIBERNATED`], `terminated`); `startError` (error preventing start).

Two snapshot-booted shell VMs sent 69 msgs each (2nd VM `from`/`took`): `setup_network` & `materialize_drives` 0.00/0.13 s; `spawn_vm` 0.07/0.18 s; `mount_extra_drives` 0.28/0.13 s; `create_container_from_image`..`connect_pod_daemon` 0.42/0.31 s; `startupCompleted` 0.78 s; `environmentSetup` 1.10/0.24 s; `waitForVmConnectionAndMarkRunning` 1.47/1.45 s.

VM boot: 0.8 s (fraction of [14–21 s](grok-sidebar-api.md#trials) launch); agent recorded 4.1 s; stream answered 8.8 s with boot done. Output may contain secrets printed by env cmds.

### Starts that fail

10 disposable agents (2026-12-25, deleted); `environment_json_override` (field 6 in `DevcontainerStartingPoint`) modified single launches (Cause → start answer: aftermath):
- **No fault** → 200: `creating` → `running`.
- **Missing GitHub branch (3 runs)** → 200: 2 streams sent only `startError` in <3 s (`The starting branch or commit "..." does not exist in ...`); `GetBackgroundComposerInfo` matched `ERROR` 2 s later; 3rd sent nothing in 12 s (`RUNNING`).
- **Same via `sortie run`** → 404 same text; no agent.
- **Unknown env build** → 400 (`Requested environment build is invalid.`); no agent.
- **Missing snapshot/Dockerfile or `install` exit 3** → 200: boots default image without snapshot/`install`; `start` & `terminals` run; `installExitCode: 0`, agent finishes; `startupWarnings`: `No usable build for your environment, so this agent started on the default image without its setup.`
- **`start` exit 4** → 200: VM stays up, agent finishes, no warning; only stream reports `startExitCode: "4"`.

None reached `failed`/`terminated`; `PodCreatingStatus` (`QUEUED`, slow step) never set. Connect refusals often use `message: "Error"` with real reason in `details[].debug.details.detail`.

### An environment in the launch request

`environment_json_override` boots SSH without modifying personal env (2026-12-25, disposable agents deleted; personal env unchanged):
- `start` + `terminals`: terminal ran 4.9–5.6 s post-request; default image, no warning.
- `terminals` only: never ran in 75 s.
- `start` only: ran.
- Personal env `install` + other `terminals`: terminal ran, `install` skipped; default image + warning.
- `start`, `terminals`, `snapshot` = current build ID: same.
- Any + `requested_environment_build_id` = current build: 400 (`Requested environment build is invalid.`).

Overrides replace personal terminals and never kept prepared snapshot.

Alternating launches 2 s apart (`sortie run` ready times): SSH in launch req (7 VMs) = 13.0–18.7 s (median 15.3 s); `--rendezvous=boot` default (7 VMs) = 15.3, 15.7, 16.9, 18.1, 39.3, 43.4, 48.5 s. 3 slow runs hit [another bug](grok-sidebar-api.md#trials) (fixed: default now 15.1–24.3 s, median 16.7 s), removing speed advantage. Overrides help first-ever repo launches without touching account env, but lose `install`/snapshots. Both variants still held agents at 75 s (2 each checked).

## What Sortie could use

- **Built (why VM gave no address):** `AttachBackgroundComposerLogs` (`updatedStatus`, exit codes; one ≤8 s read after wait fails; `startError` from `GetBackgroundComposerInfo`). Live: named failed `start`, silent on healthy VM (2.2 s each); `failed`/`terminated`/`QUEUED` tests-only.
- **Built (promptless agent check):** `initial_action_not_started` (def only, never seen set).
- **Built (missing env setup warning):** `startupWarnings` in `GetBackgroundComposerInfo` (read once after address or wait fail). Live: shown without build, silent on normal VM; Grok set warning 9.1 & 9.5 s post-request.
- **Decided against (boot SSH without editing personal env):** `environment_json_override` (field 6 in `devcontainer_starting_point`, 11): [works](#an-environment-in-the-launch-request), drops snapshot.
- **Wake VM without turn:** `WakeBackgroundComposer` (`FOLLOWUP_COMPOSE`) returned `signaled: true`, no visible effect; unneeded since [file read](grok-sidebar-api.md#idle-vm) wakes VM. Does not renew the VM's [GitHub login](grok-sidebar-api.md#github-login).
- **Agentless VM (no declines/tokens):** `CreateBackgroundComposerPod`, `AttachBackgroundComposerPod`, or `pod_id` (35): defs only; no pod-delete method found.
- **Multi-agent VM:** `same_vm_machine_owner_bc_id` (126): def only.

Unhelpful on 2nd VM ~30 s post-launch: `AttachAgentStartupTrace` (200, ends immediately without events); `GetBackgroundComposerTimings`, `ListCloudAgentRunEventsForDashboard`, `ListBackgroundComposerSnapshotsByBcId` (200, empty); `GetBackgroundComposerStatus` (`RUNNING`); `GetBackgroundComposerEnvironmentVersion` (env versions + install cmds); `GetCloudAgentDebugDetails` (404).

## Cloud agent methods

All 314 `aiserver.v1.BackgroundComposerService` methods (`*` = server stream; `Admin*` & token-returning uncalled):

- **Agent store (27):** AbortAgentStoreMultipartWrites, AcquireAgentStoreFileLock, CheckAgentStoreVersions, CompleteAgentStoreMultipartWrites, DeleteAgentStoreFiles, DiscardSeededAgentStore, GetAgentStoreFileLock, ListAgentStoreDirectory, ListAgentStoreEntries, ListAgentStoreFiles, ListAgentStoreTombstones, ListAgentStores, ListSharedAgentStores, MintAgentStoreToken, PresignAgentStoreReads, PresignAgentStoreWrites, ReadAgentStoreFile, RecordAgentStoreListingVersionAudit, ReleaseAgentStoreFileLock, RenewAgentStoreFileLock, RmdirAgentStore, SeedAgentStoreFiles, SetAgentStoreDocumentVisibility, ShareAgentStore, UndeleteAgentStoreFiles, UnshareAgentStore, WriteAgentStoreDocument
- **Private workers and pools (26):** AdminListUserPrivateWorkers, BatchGetPrivateWorkers, ClaimPendingPrivateWorkerRequest, ClearWorkerManager, CreatePrivateWorkerPoolTrust, CreateProjectWorker, DeletePrivateWorkerPoolTrust, DeregisterPrivateWorkerPool, FailPrivateWorkerClaim, GetPrivateWorker, GetPrivateWorkerPoolAccess, GetPrivateWorkersSummary, ListPendingPrivateWorkerRequests, ListPrivateWorkerPoolTrusts, ListPrivateWorkerPools, ListPrivateWorkerSetupManifests, ListPrivateWorkers, ListWorkersForManager, RegisterPrivateWorkerPool, ReleasePrivateWorker, ReleasePrivateWorkerClaim, SetWorkerManager, StreamPendingPrivateWorkerRequests\*, UpdatePrivateWorkerPoolAccess, UpdatePrivateWorkerPoolTrust, UpdateProjectWorkerModel
- **Projects (45):** DeclineProjectInvite, DeleteStagedProjects, DeliverMainBotEvalEvent, DismissStagedProject, EnsureMainBot, EnsureProjectGroupChat, GetProjectInviteSeatChoice, GetProjectSections, GetProjectShareLink, GetProjectSlackInstallState, GetProjectTrackedTasks, InstallProjectSlackApp, InviteToProject, JoinProject, ListMyProjectInvites, ListNamedAgentSessions, ListNamedAgents, ListPlacementGrants, ListPlacementRepoCandidates, ListProjectClosedTrackedTasks, ListProjectServiceAccountChats, ListProjectSessions, ListProjectSubtrees, ListStagedProjects, MigrateProjectJoinByLink, MigrateProjectTrackedTasks, MutateProjectTrackedTasks, PreviewProjectTrackedTasksMigration, PreviewStagedProjects, ReinstallProjectSlackApp, RemoveFromProject, ResetProjectShareLink, ResolveProjectShareLink, SeedStagedProjects, SetProjectJoinByLink, SetProjectServiceAccounts, SetProjectSlackAppIcon, SetProjectSlackPublicJoin, StartProjectSlackConnect, SuggestProjectForChat, UninstallProjectSlackApp, UpdatePlacementGrants, UpdateProjectAppearance, UpdateProjectAvatar, UpdateProjectSections
- **Environments and builds (42):** AttachEnvironmentBuildLog\*, CancelEnvironmentBuild, DeletePersonalEnvironmentJson, DeleteTeamEnvironment, DuplicateEnvironment, GetBackgroundComposerEnvironmentVersion, GetEnvironment, GetEnvironmentActiveBuild, GetEnvironmentBuild, GetEnvironmentBuildConfig, GetEnvironmentBuildSettings, GetEnvironmentComposableLayer, GetEnvironmentHistory, GetEnvironmentJsonCandidates, GetEnvironmentPersistentRecurringBuildFailures, GetPersonalEnvironmentJson, ListEnvironmentBuilds, ListEnvironmentComposableLayerVersions, ListEnvironments, ListPersonalEnvironments, ListReposWithLocalEnvironment, ListTeamEnvironments, MigrateEnvironmentToOrigin, PublishEnvironment, PublishPersonalEnvironment, RenameEnvironment, ResolveOrCreateDraftEnvironment, ResolveOrCreateMultiRepoEnvironment, RestoreEnvironmentComposableLayerVersion, RestoreEnvironmentVersion, SetEnvironmentVmAccess, SetPersonalEnvironmentJson, SetTeamEnvironmentJson, SnapshotAndSaveEnvironment, StartChangeMonitorOnboarding, StartCloudOnboarding, StartCloudOnboardingHeuristicEnvSetup, TriggerEnvironmentBuild, UpdateBackgroundComposerEnvironment, UpdateEnvironmentBuild, UpdateEnvironmentBuildSettings, UpdateEnvironmentComposableLayer
- **Keyrings and secrets (15):** CopyTeamSecretsToKeyring, CreateKeyring, CreateKeyringFromTeamSecrets, CreateKeyringSecret, DeleteKeyring, GetKeyring, GrantKeyringPermissions, ListKeyringGrants, ListKeyringSecrets, ListKeyrings, RenameKeyring, RevokeKeyringPermissions, RevokeKeyringSecret, UpdateKeyringPermissions, UpdateKeyringSecret
- **Snapshots, pods and prewarming (12):** AttachBackgroundComposerPod\*, ChangeBackgroundComposerSnapshotVisibility, CreateBackgroundComposerPod, CreateBackgroundComposerPodSnapshot, GetBackgroundComposerSnapshotInfo, GetBackgroundComposerSnapshotState, ListBackgroundComposerSnapshotStatusesByBcIds, ListBackgroundComposerSnapshotsByBcId, PreWarmPod, StartBackgroundComposerFromSnapshot, WarmCursorServerDownload, WatchBackgroundComposerSnapshotState\*
- **Machine files and desktop (16):** AdminCycleBackgroundComposerMachine, DesktopLease, ExportMachineFile\*, GetCursorFilesUrl, GetCursorServerUrl, GetMachine, GetMachineResourceUsage, ListMachineDirectory, ListWorkspaceFiles, OpenUrlInMachineDesktopBrowser, ReadBinaryFile, ReadCanvas, ReadMachineBinaryFile, ReadMachineTextFile, WriteCanvas, WriteMachineTextFile
- **Pull requests and GitHub (31):** AddPullRequestReviewComment, BatchRefreshPullRequestStatus, CheckPullRequestMergeability, ConvertPullRequestFromDraft, DeletePullRequestReviewComment, DisablePullRequestAutoMerge, EnablePullRequestAutoMerge, FetchAllInstallationRepos, GetBackgroundComposerPullRequest, GetBackgroundComposerRepositoryInfo, GetDetailedPullRequestStatus, GetGithubAccessTokenForRepos, GetGithubInstallations, GetPrAgentAttribution, GetPullRequestCommits, GetPullRequestDiscussions, GetPullRequestMergeStatus, GetPullRequestTimelineEvents, GetRepositoryBranches, GetRepositoryDefaultBranch, ListPrBackgroundComposers, MakeGithubRequest, MakePRBackgroundComposer, MergePullRequest, OpenPRBackgroundComposer, RefreshGithubAccessTokenInBackgroundComposer, ReplyToReviewThread, ResolveReviewThread, StartGithubStreamingForFollowup, UnresolveReviewThread, UpdatePullRequestBranch
- **Follow-ups (9):** AddAsyncFollowupBackgroundComposer, DeletePendingFollowup, ListPendingFollowups, MarkFollowupEditing, ReorderPendingFollowup, StartLinearStreamingForFollowup, StartSlackStreamingForFollowup, SubmitPendingFollowupNow, UpdatePendingFollowup
- **Chat apps, voice and push (11):** CloseEventSubscription, CompleteSlackSignIn, DeleteLiveActivity, DeletePushNotificationToken, ExecuteCloudAgentVoiceTool, ListEventSubscriptions, RedeemSlackSignInLink, RegisterPushNotificationToken, SaveCloudAgentVoiceCall, SetMessageReaction, SyncLiveActivity
- **Sharing and artifacts (11):** CreateAgentShare, GetAgentSharePreview, GetBackgroundComposerArtifact, GetBackgroundComposerArtifactBytes, GetPublicBackgroundComposerArtifact, ListBackgroundComposerArtifacts, ListSharedBackgroundComposerArtifacts, SetBackgroundComposerVisibility, ShareBackgroundComposerArtifact, StreamBackgroundComposerArtifact\*, UnshareBackgroundComposerArtifact
- **Status, logs and history (33):** AbortPromptUpload, AdminListActiveBackgroundComposers, AggregateCloudAgentRunsForDashboard, AttachAgentStartupTrace\*, AttachBackgroundComposer\*, AttachBackgroundComposerLogs\*, AttachCloudAgentTurnProgress\*, CompletePromptUpload, GetBackgroundComposerChangesHash, GetBackgroundComposerConversation, GetBackgroundComposerDiffDetails, GetBackgroundComposerInfo, GetBackgroundComposerName, GetBackgroundComposerPrompt, GetBackgroundComposerStatus, GetBackgroundComposerTimings, GetBackgroundComposerVmUsage, GetCloudAgentDebugDetails, GetCloudAgentMemoryDbLogs, GetCloudAgentRunForDashboard, GetConversationPage, GetLatestAgentConversationState, GetOptimizedDiffDetails, GetTurnSummaryBackgroundComposer, ListBackgroundComposerChildren, ListBackgroundComposers, ListCloudAgentRunEventsForDashboard, ListCloudAgentRunsForDashboard, ListDetailedBackgroundComposers, ListPluginConsentGrants, PresignPromptUpload, StreamBackgroundComposerUpdates\*, StreamConversation\*
- **Agent lifecycle and settings (36):** AdminKillAllActiveBackgroundComposers, AdminKillBackgroundComposer, AdvanceBackgroundComposerReadCursor, ArchiveBackgroundComposer, ArchiveRepoBackgroundComposers, CancelBackgroundComposerToolCall, CancelModelRoutingLoadTest, CommitBackgroundComposer, DeleteBackgroundComposer, EnsureModelRoutingLoadTestStarted, FetchBackgroundComposer, ForkBackgroundComposer, GetBackgroundComposerRepoUrl, GetBackgroundComposerUserSettings, GetBlobForAgentKV, InjectBackgroundComposerContext, MarkBackgroundComposerRead, MarkBackgroundComposerUnread, MuteBackgroundComposers, NotifyBackgroundComposerShown, PauseBackgroundComposer, PinBackgroundComposers, PublishBackgroundComposerTempRepo, RenameBackgroundComposer, ReparentBackgroundComposer, ResolveOwningTeam, ResumeBackgroundComposer, RevokePluginConsentGrant, StartSideChatBackgroundComposer, SubmitInteractionResponseBackgroundComposer, UnmuteBackgroundComposers, UnpinBackgroundComposers, UpdateBackgroundComposerExperimentalModelOptOut, UpdateBackgroundComposerUserSettings, VerifyBackgroundComposerAccess, WakeBackgroundComposer

[Grok sidebar and machine API](grok-sidebar-api.md) · [Grok dashboard API](grok-dashboard-api.md) · [Token and cache use](grok-token-usage.md) · [Grok backend](../backend/grok.md) · [Documentation](../README.md)
