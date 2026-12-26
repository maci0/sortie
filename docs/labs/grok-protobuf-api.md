# Protobuf definitions in the Grok CLI

Extracted 2026-12-25 from grok CLI 2.0.25 and 2.0.15. This page records which services and messages the CLI contains, how they were read, how far they can be trusted and [what Sortie could use](#what-sortie-could-use). The routes are undocumented and may change without notice.

## Findings

- **Nearly complete.** 190 `.proto` files with 39 services, 2,215 methods, 8,189 messages and 1,018 enums compile with `protoc`. Another 81 messages exist only in the Rust binary and are [partly typed](#rust-only-messages).
- **Boot events per VM.** `AttachBackgroundComposerLogs` streams each boot step with its time, the exit codes of the environment's commands and the VM's status, failure reason included. Sortie quotes them when a launch gets no address.
- **Launch answer.** `StartBackgroundComposerFromSnapshotResponse` has a field `initial_action_not_started` (7), new in 2.0.25. None of 8 accepted starts set it.
- **An environment for one launch.** `environment_json_override` in the launch request replaces the environment for one agent. It started SSH at boot in a [trial](#an-environment-in-the-launch-request), without the prepared snapshot. Sortie does not use it.
- **A VM without an agent.** `CreateBackgroundComposerPod` returns a pod ID and takes no prompt. Not tried.

## Method

1. **JavaScript:** unpacked `host-dist/bin/xai-grok-agent-host.cjs` and `cursor-worker/*.index.js` under `~/.grok/runtime/HASH/`; cut generated protobuf classes (retaining names, field numbers, types, original file paths) and service defs, ran offline in Node (no network/HOME) to dump JSON.
2. **Union:** merged 2.0.25 daemon, 2.0.15 daemon, and worker (identical in both) by field with zero contradictions.
3. **Rust:** stripped binary (no descriptors); script followed field-number decode branches across all 3,300 decode functions using error strings for message/field names.
4. **`.proto` files:** generated per original path (12 guessed paths for out-of-module services marked by comment).

| Check | Result |
|---|---|
| Compiled descriptors against the extraction | no difference in any message, enum or service |
| Message names and methods that a bundle mentions and the extraction lacks | none. The first pass missed 30 methods that 2.0.25 keeps as separate constants |
| Messages found both in Rust and in JavaScript | 1,144. In 1,133, every field number and name agrees |
| The other 11 | three share a name with an unrelated message. Eight have numbers the JavaScript lacks, not checked one by one |
| `bc_id` (22), which Sortie sends in each launch | matches |

The files are in [`grok-protobuf/`](grok-protobuf/README.md). The extraction scripts are not in this repository. They are in `~/.cache/grok-re/protos` on the extraction host, with a README for a rerun.

## Checking for changes

Check after a `grok` CLI update (new directory under `~/.grok/runtime/HASH`) or periodically when working on the Grok backend. Extraction scripts live in `~/.cache/grok-re/protos` and need `bun`, `node`, `bwrap`, `protoc`, and `uv` (`bun install` once).

1. **JavaScript bundles:** run `./run.sh ~/.grok/runtime/HASH out-VERSION` (slices and runs offline via `bwrap` without `HOME` or network), then `python3 merge.py out-VERSION ~/.grok/runtime/HASH`. The last line must report `0` missing names.
2. **Union and generate:** add `out-VERSION` as the first source in `union.py`, run `python3 union.py && python3 gen.py`, and compile `proto/` with `protoc`.
3. **Rust binary:** `push.pkl` holds `DecodeError::push`'s address for 2.0.25, and `rustonly.py` hardcodes helper addresses for 2.0.25. Re-find `DecodeError::push` by disassembling a function that uses a message name (e.g. `ForgetRequest`) with `xref.py`, then run `all.py`, `cmp.py`, `rustonly.py`, and `genrust.py` with `uv run --no-project --with numpy,capstone`.
4. **Diff and update:** compare the regenerated `proto/` and `proto-rust/` against [`grok-protobuf/`](grok-protobuf/README.md) (especially `BackgroundComposerService`, `StartBackgroundComposerFromSnapshot*`, `GetBackgroundComposerInfo*`, and `AttachBackgroundComposerLogs*`). Copy updated files into `docs/labs/grok-protobuf/{javascript,rust}/`, recompile with the commands in `grok-protobuf/README.md`, record changes in this page, and append a `docs/provenance.md` row if Sortie changes.

Tree-shaken absences do not imply server removal (for example, `WakeBackgroundComposer` still works).

## Services

| Service | Methods | Subject |
|---|---:|---|
| `aiserver.v1.DashboardService` | 1,278 | accounts, teams, billing, keys, plugins ([routes tried](grok-dashboard-api.md)) |
| `aiserver.v1.BackgroundComposerService` | 314 | cloud agents and their VMs ([listed below](#cloud-agent-methods)) |
| `aiserver.v1.AiService` | 207 | models, completion, web search |
| `agent.v1.AgentHostService` | 86 | the local daemon behind the TUI |
| `grok.agenthost.v1.GrokAgentHostService` | 63 | workflows and settings of that daemon |
| `agent.v1.ControlService` | 34 | the daemon inside a VM: commands, files, artifacts, environment variables |
| `scmapi.v0.ScmService` | 30 | repositories |
| `aiserver.v1.AgentStoreService` | 28 | files that agents share |
| `agent.v1.AgentService` | 20 | agent runs |
| `aiserver.v1.RepositoryService` | 19 | code index |
| `aiserver.v1.RemoteAgentHostPresenceService` | 17 | remote control of a local daemon |
| `aiserver.v1.ChatService` | 14 | chat |
| `aiserver.v1.AnalyticsService`, `McpToolService`, `FileSyncService`, `UploadService` | 9 each | |
| `agent.v1.LifecycleService` | 9 | claim, renew and reset a worker |
| `aiserver.v1.HealthService`, `InferenceService` | 7 each | |
| `aiserver.v1.CmdKService`, `GitIndexService` | 6 each | |
| `aiserver.v1.MetricsService`, `agent.v1.AgentHostSurfaceTestHooks` | 4 each | |
| `agent.v1.AgentHostMemoryService`, `agent.v1.PrivateWorkerBridgeExternalService`, `aiserver.v1.ServerConfigService` | 3 each | |
| `aiserver.v1.PrivateInferenceService`, `agent.v1.AgentHostNetworkService`, `PrivateWorkerApiService`, `ExecService` | 2 each | |
| `aiserver.v1.BidiService`, `ReplayChatService`, `agent.v1.AgentHostDebugShellHooks` and six telemetry services of `aiserver.v1` | 1 each | |

2,076 methods are unary, 122 stream from the server, 1 from the client and 16 both ways.

### Services only in Rust

| Service | Methods | Known |
|---|---:|---|
| `grok.memory.v1.MemoryService` | 25 | all requests, seven responses by name. The other 18 responses are not tied to a method |
| `aiserver.v1.AutomationsService` | 9 | method names |
| `xai.explorer.v1.Agent` | 4 | two responses |
| `aiserver.v1.VmDaemonService` | 3 | method names. The CLI calls it on `127.0.0.1` |
| `aiserver.v1.SCMService` | 1 | `BatchGetPullRequests`, both messages in JavaScript |

## Rust-only messages

| Package | Messages | Subject |
|---|---:|---|
| `grok.memory.v1` | 47 | notes and files of the agent memory, export bundles, a token budget per 24 hours |
| `agent.v1` | 19 | approval prompts, `KillTask*`, `ModelCallUsageUpdate` |
| `aiserver.v1` | 7 | reasons for refused remote control, sandbox settings |
| unknown | 6 | hook runs |
| `xai.explorer.v1` | 2 | worktrees |

Compiled code does not distinguish `int32`/`uint32`/enum or `int64`/`uint64` (marked by comment), and drops enum value names and most `oneof` variant names. 8 additional messages are public defs (OpenTelemetry, SPIFFE, `google.rpc`, `google.protobuf`).

`ModelCallUsageUpdate` carries input, output, cache read, cache write, and reasoning tokens ([accessible counters](grok-token-usage.md)).

## Changes from 2.0.15 to 2.0.25

Daemon gained 146 messages, 161 fields, 45 methods; 1,139 messages, 425 methods, 15 services were tree-shaken (absence does not imply server removal: `WakeBackgroundComposer` still works).

| New | Meaning for Sortie |
|---|---|
| `StartBackgroundComposerFromSnapshotResponse.initial_action_not_started` (7) | see [below](#what-sortie-could-use) |
| `StartBackgroundComposerFromSnapshotRequest` 157 to 159: `promo_campaign_attribution`, `routed_project_root_ids`, `user_picked_model` | none |
| `GetBackgroundComposerInfoRequest.adopt_watch` (7) | unknown |
| `AgentHostMemoryService`, `AgentHostNetworkService`, `ListLlmGatewayAvailableModels`, `PushAgentHostSurfaceTeamSettings`, `ForgetCredentialHelperTokens` | none, local daemon |

Most other additions concern organizations, custom roles and bots.

## Boot events

`POST /aiserver.v1.BackgroundComposerService/AttachBackgroundComposerLogs` with `{"bcId": "bc-..."}` is a Connect server stream, framed like the [update stream](grok-sidebar-api.md#update-stream). It repeats all events since the VM's creation, then stays open without a final message. `lastEventId` and `lastSetupEventId` exist for resuming. Not tried. Reading the replay took about 1.2 s. A second without messages marked its end.

| Response field | Content |
|---|---|
| `event.event` | an `anyrun.v1.PodEvent`: a step's start or end, output and exit code of install and start commands, image pulls, snapshots, or `error` |
| `event.waterfallUpdate` | the same steps as a tree |
| `updatedStatus` | `creating`, `running`, `failed` or `terminated`. `failed` has a reason, details and one of 22 error reasons such as `NO_CAPACITY`, `SNAPSHOT_RESTORE_FAILED` and `POD_HIBERNATED` |
| `startError` | an error that prevented the start |

Two shell VMs started from the repository's snapshot sent 69 messages each. The second one:

| Step | From | Took |
|---|---:|---:|
| `setup_network`, `materialize_drives` | 0.00 s | 0.13 s |
| `spawn_vm` | 0.07 s | 0.18 s |
| `mount_extra_drives` | 0.28 s | 0.13 s |
| `create_container_from_image` to `connect_pod_daemon` | 0.42 s | 0.31 s |
| `startupCompleted` | 0.78 s | |
| `environmentSetup` | 1.10 s | 0.24 s |
| `waitForVmConnectionAndMarkRunning` | 1.47 s | 1.45 s |

VM was up 0.8 s after its first event (small fraction of [14–21 s](grok-sidebar-api.md#trials) launch). Agent recorded at 4.1 s; stream opened then answered at 8.8 s with boot done. The stream includes command output, so secrets printed by environment commands can appear.

### Starts that fail

Ten disposable agents on 2026-12-25, since deleted. `environment_json_override` (6 in `DevcontainerStartingPoint`) changed the environment for one agent at a time, not the account's.

| Cause | Start answer | Afterwards |
|---|---|---|
| None | 200 | `creating`, then `running` |
| Branch missing on GitHub, 3 runs | 200 | two streams sent only `startError`, under 3 s after the answer: `The starting branch or commit "..." does not exist in ...`. `GetBackgroundComposerInfo` had the same text and status `ERROR` 2 s later. The third stream sent nothing in 12 s, and the status was still `RUNNING` |
| The same through `sortie run` | 404 with that text | no agent |
| Unknown environment build | 400, `Requested environment build is invalid.` | no agent |
| Override with a missing snapshot, a missing Dockerfile, or an `install` that exits with 3 | 200 | the VM starts on the default image, without the snapshot and without running `install`. `start` and `terminals` still run. Every `installExitCode` is `0` and the agent finishes. `startupWarnings` in `GetBackgroundComposerInfo` says: `No usable build for your environment, so this agent started on the default image without its setup.` |
| Override with only a `start` that exits with 4 | 200 | the command runs, the VM stays up and the agent finishes, without a warning. Only the stream tells, with `startExitCode: "4"` |

No VM reached `failed` or `terminated`. A `PodCreatingStatus` can name a phase, `QUEUED` included, and a slow step. Neither was seen set.

Refusals are Connect errors whose `message` is often just `Error`. The explanation is in `details[].debug.details.detail`.

### An environment in the launch request

`environment_json_override` can start SSH at boot without your personal Grok environment. Tested on 2026-12-25 with disposable agents of one repository, since deleted. The personal environment was byte-identical afterwards.

| Override | Result |
|---|---|
| `start` and `terminals` | the terminal ran 4.9 to 5.6 s after the request. Default image, no warning |
| Only `terminals` | the terminal did not run in 75 s |
| Only `start` | the command ran |
| Personal environment with its `install`, and other `terminals` | the terminal ran, `install` did not. Default image, with the warning above |
| `start`, `terminals` and `snapshot` set to the current build's ID | the same |
| Any of them with that build in `requested_environment_build_id` | 400, `Requested environment build is invalid.` |

The override replaces the personal environment: its terminals did not run. No combination kept the prepared snapshot.

A trial build of Sortie put the ordinary SSH bootstrap of the launch into such a terminal, with its topic and listener address. That needs no boot note and no change to the account. Launches alternated, 2 s apart, and times count from the start of `sortie run`:

| Launch | VMs | Ready |
|---|---:|---|
| SSH in the launch request | 7 | 13.0 to 18.7 s, median 15.3 s |
| `--rendezvous=boot`, default | 7 | 15.3, 15.7, 16.9, 18.1, 39.3, 43.4, 48.5 s |

The three slow ones had [another cause](grok-sidebar-api.md#trials), since fixed. With the fix the default took 15.1 to 24.3 s, median 16.7 s, so speed is no argument for the override. What it has is a fast first launch in a repository and an untouched account. What it loses is whatever your environment's `install` or snapshot sets up. The agents of both variants still held their turn after 75 s, where this was checked (2 each).

## What Sortie could use

| Use | Definition | Evidence |
|---|---|---|
| Built: say why a VM gave no address | `AttachBackgroundComposerLogs`: `updatedStatus`, exit codes. One read of up to 8 s after the wait failed. `startError` comes from `GetBackgroundComposerInfo` | live: named the failed `start` command, and nothing on a healthy VM, in 2.2 s each. `failed`, `terminated` and `QUEUED` only in tests |
| Built: detect at once that the agent got no prompt | `initial_action_not_started` | definition only, never seen set |
| Built: say that a VM started without the environment's setup | `startupWarnings` in `GetBackgroundComposerInfo`, read once after the address arrived or the wait failed | live: shown for a VM without a build, nothing for a normal one. Grok set the warning 9.1 and 9.5 s after the request |
| Decided against: start SSH at boot without changing your personal Grok environment | `environment_json_override` (6 in `devcontainer_starting_point`, 11) | [works](#an-environment-in-the-launch-request), without the prepared snapshot |
| Wake a VM without an agent turn | `WakeBackgroundComposer`, reason `FOLLOWUP_COMPOSE` | answered `signaled: true` without visible effect. Not needed, since [a file read](grok-sidebar-api.md#idle-vm) wakes the VM |
| A VM without an agent, so nothing declines and no tokens are spent | `CreateBackgroundComposerPod`, `AttachBackgroundComposerPod`, or `pod_id` (35) in the launch request | definitions only. No method that deletes such a pod was found |
| Several agents on one VM | `same_vm_machine_owner_bc_id` (126) | definition only |

These calls told nothing on the second VM about 30 s after launch:

| RPC | Answer |
|---|---|
| `AttachAgentStartupTrace` | 200, ends at once without events |
| `GetBackgroundComposerTimings`, `ListCloudAgentRunEventsForDashboard`, `ListBackgroundComposerSnapshotsByBcId` | 200, empty |
| `GetBackgroundComposerStatus` | `RUNNING` |
| `GetBackgroundComposerEnvironmentVersion` | the environment's versions, with install commands |
| `GetCloudAgentDebugDetails` | 404 |

## Cloud agent methods

All 314 methods of `aiserver.v1.BackgroundComposerService`, grouped by name. `*` marks a server stream. `Admin*` methods and those that return tokens were not called.

| Subject | Count | Methods |
|---|---:|---|
| Agent store | 27 | `AbortAgentStoreMultipartWrites`, `AcquireAgentStoreFileLock`, `CheckAgentStoreVersions`, `CompleteAgentStoreMultipartWrites`, `DeleteAgentStoreFiles`, `DiscardSeededAgentStore`, `GetAgentStoreFileLock`, `ListAgentStoreDirectory`, `ListAgentStoreEntries`, `ListAgentStoreFiles`, `ListAgentStoreTombstones`, `ListAgentStores`, `ListSharedAgentStores`, `MintAgentStoreToken`, `PresignAgentStoreReads`, `PresignAgentStoreWrites`, `ReadAgentStoreFile`, `RecordAgentStoreListingVersionAudit`, `ReleaseAgentStoreFileLock`, `RenewAgentStoreFileLock`, `RmdirAgentStore`, `SeedAgentStoreFiles`, `SetAgentStoreDocumentVisibility`, `ShareAgentStore`, `UndeleteAgentStoreFiles`, `UnshareAgentStore`, `WriteAgentStoreDocument` |
| Private workers and pools | 26 | `AdminListUserPrivateWorkers`, `BatchGetPrivateWorkers`, `ClaimPendingPrivateWorkerRequest`, `ClearWorkerManager`, `CreatePrivateWorkerPoolTrust`, `CreateProjectWorker`, `DeletePrivateWorkerPoolTrust`, `DeregisterPrivateWorkerPool`, `FailPrivateWorkerClaim`, `GetPrivateWorker`, `GetPrivateWorkerPoolAccess`, `GetPrivateWorkersSummary`, `ListPendingPrivateWorkerRequests`, `ListPrivateWorkerPoolTrusts`, `ListPrivateWorkerPools`, `ListPrivateWorkerSetupManifests`, `ListPrivateWorkers`, `ListWorkersForManager`, `RegisterPrivateWorkerPool`, `ReleasePrivateWorker`, `ReleasePrivateWorkerClaim`, `SetWorkerManager`, `StreamPendingPrivateWorkerRequests`\*, `UpdatePrivateWorkerPoolAccess`, `UpdatePrivateWorkerPoolTrust`, `UpdateProjectWorkerModel` |
| Projects | 45 | `DeclineProjectInvite`, `DeleteStagedProjects`, `DeliverMainBotEvalEvent`, `DismissStagedProject`, `EnsureMainBot`, `EnsureProjectGroupChat`, `GetProjectInviteSeatChoice`, `GetProjectSections`, `GetProjectShareLink`, `GetProjectSlackInstallState`, `GetProjectTrackedTasks`, `InstallProjectSlackApp`, `InviteToProject`, `JoinProject`, `ListMyProjectInvites`, `ListNamedAgentSessions`, `ListNamedAgents`, `ListPlacementGrants`, `ListPlacementRepoCandidates`, `ListProjectClosedTrackedTasks`, `ListProjectServiceAccountChats`, `ListProjectSessions`, `ListProjectSubtrees`, `ListStagedProjects`, `MigrateProjectJoinByLink`, `MigrateProjectTrackedTasks`, `MutateProjectTrackedTasks`, `PreviewProjectTrackedTasksMigration`, `PreviewStagedProjects`, `ReinstallProjectSlackApp`, `RemoveFromProject`, `ResetProjectShareLink`, `ResolveProjectShareLink`, `SeedStagedProjects`, `SetProjectJoinByLink`, `SetProjectServiceAccounts`, `SetProjectSlackAppIcon`, `SetProjectSlackPublicJoin`, `StartProjectSlackConnect`, `SuggestProjectForChat`, `UninstallProjectSlackApp`, `UpdatePlacementGrants`, `UpdateProjectAppearance`, `UpdateProjectAvatar`, `UpdateProjectSections` |
| Environments and builds | 42 | `AttachEnvironmentBuildLog`\*, `CancelEnvironmentBuild`, `DeletePersonalEnvironmentJson`, `DeleteTeamEnvironment`, `DuplicateEnvironment`, `GetBackgroundComposerEnvironmentVersion`, `GetEnvironment`, `GetEnvironmentActiveBuild`, `GetEnvironmentBuild`, `GetEnvironmentBuildConfig`, `GetEnvironmentBuildSettings`, `GetEnvironmentComposableLayer`, `GetEnvironmentHistory`, `GetEnvironmentJsonCandidates`, `GetEnvironmentPersistentRecurringBuildFailures`, `GetPersonalEnvironmentJson`, `ListEnvironmentBuilds`, `ListEnvironmentComposableLayerVersions`, `ListEnvironments`, `ListPersonalEnvironments`, `ListReposWithLocalEnvironment`, `ListTeamEnvironments`, `MigrateEnvironmentToOrigin`, `PublishEnvironment`, `PublishPersonalEnvironment`, `RenameEnvironment`, `ResolveOrCreateDraftEnvironment`, `ResolveOrCreateMultiRepoEnvironment`, `RestoreEnvironmentComposableLayerVersion`, `RestoreEnvironmentVersion`, `SetEnvironmentVmAccess`, `SetPersonalEnvironmentJson`, `SetTeamEnvironmentJson`, `SnapshotAndSaveEnvironment`, `StartChangeMonitorOnboarding`, `StartCloudOnboarding`, `StartCloudOnboardingHeuristicEnvSetup`, `TriggerEnvironmentBuild`, `UpdateBackgroundComposerEnvironment`, `UpdateEnvironmentBuild`, `UpdateEnvironmentBuildSettings`, `UpdateEnvironmentComposableLayer` |
| Keyrings and secrets | 15 | `CopyTeamSecretsToKeyring`, `CreateKeyring`, `CreateKeyringFromTeamSecrets`, `CreateKeyringSecret`, `DeleteKeyring`, `GetKeyring`, `GrantKeyringPermissions`, `ListKeyringGrants`, `ListKeyringSecrets`, `ListKeyrings`, `RenameKeyring`, `RevokeKeyringPermissions`, `RevokeKeyringSecret`, `UpdateKeyringPermissions`, `UpdateKeyringSecret` |
| Snapshots, pods and prewarming | 12 | `AttachBackgroundComposerPod`\*, `ChangeBackgroundComposerSnapshotVisibility`, `CreateBackgroundComposerPod`, `CreateBackgroundComposerPodSnapshot`, `GetBackgroundComposerSnapshotInfo`, `GetBackgroundComposerSnapshotState`, `ListBackgroundComposerSnapshotStatusesByBcIds`, `ListBackgroundComposerSnapshotsByBcId`, `PreWarmPod`, `StartBackgroundComposerFromSnapshot`, `WarmCursorServerDownload`, `WatchBackgroundComposerSnapshotState`\* |
| Machine files and desktop | 16 | `AdminCycleBackgroundComposerMachine`, `DesktopLease`, `ExportMachineFile`\*, `GetCursorFilesUrl`, `GetCursorServerUrl`, `GetMachine`, `GetMachineResourceUsage`, `ListMachineDirectory`, `ListWorkspaceFiles`, `OpenUrlInMachineDesktopBrowser`, `ReadBinaryFile`, `ReadCanvas`, `ReadMachineBinaryFile`, `ReadMachineTextFile`, `WriteCanvas`, `WriteMachineTextFile` |
| Pull requests and GitHub | 31 | `AddPullRequestReviewComment`, `BatchRefreshPullRequestStatus`, `CheckPullRequestMergeability`, `ConvertPullRequestFromDraft`, `DeletePullRequestReviewComment`, `DisablePullRequestAutoMerge`, `EnablePullRequestAutoMerge`, `FetchAllInstallationRepos`, `GetBackgroundComposerPullRequest`, `GetBackgroundComposerRepositoryInfo`, `GetDetailedPullRequestStatus`, `GetGithubAccessTokenForRepos`, `GetGithubInstallations`, `GetPrAgentAttribution`, `GetPullRequestCommits`, `GetPullRequestDiscussions`, `GetPullRequestMergeStatus`, `GetPullRequestTimelineEvents`, `GetRepositoryBranches`, `GetRepositoryDefaultBranch`, `ListPrBackgroundComposers`, `MakeGithubRequest`, `MakePRBackgroundComposer`, `MergePullRequest`, `OpenPRBackgroundComposer`, `RefreshGithubAccessTokenInBackgroundComposer`, `ReplyToReviewThread`, `ResolveReviewThread`, `StartGithubStreamingForFollowup`, `UnresolveReviewThread`, `UpdatePullRequestBranch` |
| Follow-ups | 9 | `AddAsyncFollowupBackgroundComposer`, `DeletePendingFollowup`, `ListPendingFollowups`, `MarkFollowupEditing`, `ReorderPendingFollowup`, `StartLinearStreamingForFollowup`, `StartSlackStreamingForFollowup`, `SubmitPendingFollowupNow`, `UpdatePendingFollowup` |
| Chat apps, voice and push | 11 | `CloseEventSubscription`, `CompleteSlackSignIn`, `DeleteLiveActivity`, `DeletePushNotificationToken`, `ExecuteCloudAgentVoiceTool`, `ListEventSubscriptions`, `RedeemSlackSignInLink`, `RegisterPushNotificationToken`, `SaveCloudAgentVoiceCall`, `SetMessageReaction`, `SyncLiveActivity` |
| Sharing and artifacts | 11 | `CreateAgentShare`, `GetAgentSharePreview`, `GetBackgroundComposerArtifact`, `GetBackgroundComposerArtifactBytes`, `GetPublicBackgroundComposerArtifact`, `ListBackgroundComposerArtifacts`, `ListSharedBackgroundComposerArtifacts`, `SetBackgroundComposerVisibility`, `ShareBackgroundComposerArtifact`, `StreamBackgroundComposerArtifact`\*, `UnshareBackgroundComposerArtifact` |
| Status, logs and history | 33 | `AbortPromptUpload`, `AdminListActiveBackgroundComposers`, `AggregateCloudAgentRunsForDashboard`, `AttachAgentStartupTrace`\*, `AttachBackgroundComposer`\*, `AttachBackgroundComposerLogs`\*, `AttachCloudAgentTurnProgress`\*, `CompletePromptUpload`, `GetBackgroundComposerChangesHash`, `GetBackgroundComposerConversation`, `GetBackgroundComposerDiffDetails`, `GetBackgroundComposerInfo`, `GetBackgroundComposerName`, `GetBackgroundComposerPrompt`, `GetBackgroundComposerStatus`, `GetBackgroundComposerTimings`, `GetBackgroundComposerVmUsage`, `GetCloudAgentDebugDetails`, `GetCloudAgentMemoryDbLogs`, `GetCloudAgentRunForDashboard`, `GetConversationPage`, `GetLatestAgentConversationState`, `GetOptimizedDiffDetails`, `GetTurnSummaryBackgroundComposer`, `ListBackgroundComposerChildren`, `ListBackgroundComposers`, `ListCloudAgentRunEventsForDashboard`, `ListCloudAgentRunsForDashboard`, `ListDetailedBackgroundComposers`, `ListPluginConsentGrants`, `PresignPromptUpload`, `StreamBackgroundComposerUpdates`\*, `StreamConversation`\* |
| Agent lifecycle and settings | 36 | `AdminKillAllActiveBackgroundComposers`, `AdminKillBackgroundComposer`, `AdvanceBackgroundComposerReadCursor`, `ArchiveBackgroundComposer`, `ArchiveRepoBackgroundComposers`, `CancelBackgroundComposerToolCall`, `CancelModelRoutingLoadTest`, `CommitBackgroundComposer`, `DeleteBackgroundComposer`, `EnsureModelRoutingLoadTestStarted`, `FetchBackgroundComposer`, `ForkBackgroundComposer`, `GetBackgroundComposerRepoUrl`, `GetBackgroundComposerUserSettings`, `GetBlobForAgentKV`, `InjectBackgroundComposerContext`, `MarkBackgroundComposerRead`, `MarkBackgroundComposerUnread`, `MuteBackgroundComposers`, `NotifyBackgroundComposerShown`, `PauseBackgroundComposer`, `PinBackgroundComposers`, `PublishBackgroundComposerTempRepo`, `RenameBackgroundComposer`, `ReparentBackgroundComposer`, `ResolveOwningTeam`, `ResumeBackgroundComposer`, `RevokePluginConsentGrant`, `StartSideChatBackgroundComposer`, `SubmitInteractionResponseBackgroundComposer`, `UnmuteBackgroundComposers`, `UnpinBackgroundComposers`, `UpdateBackgroundComposerExperimentalModelOptOut`, `UpdateBackgroundComposerUserSettings`, `VerifyBackgroundComposerAccess`, `WakeBackgroundComposer` |

[Grok sidebar and machine API](grok-sidebar-api.md) · [Grok dashboard API](grok-dashboard-api.md) · [Token and cache use](grok-token-usage.md) · [Grok backend](../backend/grok.md) · [Documentation](../README.md)
