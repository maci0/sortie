# Ideas

## GitHub API access for Gauntlet workers

Deferred forwarding the host's GitHub token over SSH for API-needing jobs (workers would inherit its permissions). [Gauntlet](../profiles/gauntlet.md) copies Git author identity and microagent config while keeping the token on the host.

## Launcher-generated tailcat key

Deferred generating the VM's tailcat key locally to know its address before boot without rendezvous. [tailcat](../rendezvous/tailcat.md) keeps the launcher's key local and sends only an address; the proposed Grok boot terminal would store a private key with Cursor, violating the SSH-only secrets rule. [Lab report](../labs/address-discovery-and-profile-e2e.md#address-discovery-without-ntfy)

## Grok dashboard calls

`TriggerEnvironmentBuild` is called best-effort after `install` updates in `internal/backend/grokenv.go`. Not built: setting `TS_AUTHKEY` via `DashboardService/CreateBackgroundComposerSecretBatch` for `--rendezvous=tailnet`. Both work with the grok CLI login but are undocumented. [Dashboard API lab](../labs/grok-dashboard-api.md)

## Keep a Grok VM awake without an agent turn

Implemented via `grok.Wake` (`ReadMachineTextFile` on `/proc/uptime`): `sortie keepalive --no-turn` polls on a 5m default interval, and explicit SSH dials auto-wake suspended Grok VMs once on transient failure (`vm.WithWake`). Both 5- and 10-minute reads held working and idle VMs awake for 4 hours, while `GetMachine` alone did not. Untested: beyond 4 hours and intervals over 10 minutes. [Sidebar and machine API lab](../labs/grok-sidebar-api.md#idle-vm)

## Hold a Grok VM without its agent

Implemented strictly opt-in via `sortie run --backend=grok --no-hold`: ends the agent turn once SSH is up (and pauses `--rendezvous=boot` agents with `PauseBackgroundComposer` when no `--message` is given), avoiding the wait's 1.6 model steps an hour and hold refusals. Requires an online host (`keepalive` defaults to 5m `/proc/uptime` reads without turns, and explicit SSH dials auto-wake once). 5- and 10-minute reads held working and idle VMs for 4 hours. Open: beyond 4 hours and intervals over 10 minutes. [Idle VM](../labs/grok-sidebar-api.md#idle-vm)

## Keep a Grok VM awake from inside, without its agent

Not built. Grok's API needs the Grok login, which must not be on a VM. Tested: local work, outbound `curl`, and reading `/proc/uptime` on the VM did not keep it awake (`work-none` paused 14.9 min after start), while a background `wait.sh` started by the agent held the VM for 4 hours (`bg`). [Idle VM](../labs/grok-sidebar-api.md#idle-vm)

## Grok environment for one launch

Decided against, after a test: `environment_json_override` in the launch request starts SSH at boot without writing your personal Grok environment. 7 of 7 trial launches were ready in 13.0 to 18.7 s. The VM then starts on the default image, without the setup and snapshot of your environment, so it does not suit every launch. Only a first launch in a repository without a personal environment would lose nothing (it now waits 36 to 109 s for the agent and writes to your account), which does not justify a second launch path. Reconsider if Grok keeps the snapshot with an override. [Protobuf lab](../labs/grok-protobuf-api.md#an-environment-in-the-launch-request)

## Local SSH connection multiplexer daemon

Implemented as `sortie mux start|status|stop` (`internal/vm/mux*.go`, `internal/cli/mux*.go`) on Linux and macOS (disabled on Windows).

## SSH-tunneled guest helper (`sortie-agent`)

Implemented strictly opt-in via `SORTIE_AGENT` (disabled by default) in `internal/agent` and `cmd/sortie-agent`: zero-dependency Go helper over SSH stdio serving `ping`, `stats` (optional `nvidia-smi`), `inventory`, `machine`, `run_state`, `health`, and `sync_inspect`. Covers `stats`, `inspect`, `health`, `sync`, `wait`, `reconcile --watch`, `ls --watch`, and `supervisor`; `doctor` checks `SORTIE_MUX` and `SORTIE_AGENT`.

## Resident guest daemon for offline-resilient supervision

Implemented strictly opt-in via `SORTIE_AGENT` + `SORTIE_AGENT_DAEMON=1` (`internal/agent`, `cmd/sortie-agent --daemon`/`--proxy`, `sortie agent status|events|metrics|stop`): Unix socket `0600` in `0700` dir guarded by `flock`, enforcing `--timeout`/`--ttl`/`--restart=on-failure` locally with persisted plans, 30-min metric and 512-event ring buffers, symlink-safe `log_tail`, and stop refusal while plans remain active (unless `--force`). Host-side `supervisor` remains as fallback.

## Grok's own reason for a failed start

Implemented: `AttachBackgroundComposerLogs` (VM status and exit codes only, never raw command output) and `initial_action_not_started` (field 7) are wired into Grok launch diagnostics and non-boot prompt recovery. [Protobuf lab](../labs/grok-protobuf-api.md#what-sortie-could-use)

## A Grok VM without an agent

Not built: `CreateBackgroundComposerPod` takes no prompt (no agent refusals or token spend). Schema audit across all extracted `.proto` services found only `CreateBackgroundComposerPod`, `AttachBackgroundComposerPod`, `CreateBackgroundComposerPodSnapshot`, and `PreWarmPod` referencing `pod_id`, with no delete or terminate RPC—so pod creation stays unbuilt to avoid leaking slots. `same_vm_machine_owner_bc_id` (field 126) still creates a second Grok agent/turn, whereas Sortie already shares VMs over SSH/tmux. [Protobuf lab](../labs/grok-protobuf-api.md#what-sortie-could-use)
