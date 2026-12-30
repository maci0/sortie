# Ideas

## GitHub API access for Gauntlet workers

Deferred forwarding host GitHub token over SSH (workers inherit perms). [Gauntlet](../profiles/gauntlet.md) copies Git author + microagent config; token stays on host.

## Launcher-generated tailcat key

Deferred local VM tailcat keygen (known addr pre-boot sans rendezvous). [tailcat](../rendezvous/tailcat.md) keeps launcher key local, sends addr only; Grok boot terminal would store private key w/ Cursor, violating SSH-only secrets rule. [Lab](../labs/address-discovery-and-profile-e2e.md#address-discovery-without-ntfy)

## Grok dashboard calls

Built: best-effort `TriggerEnvironmentBuild` after `install` updates (`internal/backend/grokenv.go`). Unbuilt: `DashboardService/CreateBackgroundComposerSecretBatch` for `TS_AUTHKEY` (`--rendezvous=tailnet`). Both work w/ grok CLI login, undocumented. [Lab](../labs/grok-dashboard-api.md)

## Keep or hold a Grok VM without an agent turn

Built: `grok.Wake` (`ReadMachineTextFile` `/proc/uptime`), opt-in `sortie run --backend=grok --no-hold` (ends turn once SSH up; pauses `--rendezvous=boot` agents via `PauseBackgroundComposer` if no `--message`, avoiding hold tokens/refusals). `sortie keepalive --no-turn` polls 5m default (online host); explicit SSH dials auto-wake suspended Grok VMs once (`vm.WithWake`). 5m/10m reads kept working/idle VMs awake 4h (`GetMachine` alone did not keep it awake); >4h or >10m untested. [Lab](../labs/grok-sidebar-api.md#idle-vm)

## Keep a Grok VM awake from inside, without its agent

Unbuilt: Grok API needs Grok login (forbidden on VM). Tested: local work, outbound `curl`, in-VM `/proc/uptime` read did not keep it awake (`work-none` paused 14.9m); agent-started background `wait.sh` (`bg`) held 4h. [Lab](../labs/grok-sidebar-api.md#idle-vm)

## Grok environment for one launch

Rejected: `environment_json_override` starts boot SSH without touching personal env (7/7 ready 13.0–18.7s) but boots default image sans `install`/snapshots. Only first-ever repo launch loses nothing (vs 36–109s agent setup); not worth 2nd path unless snapshots preserved. [Lab](../labs/grok-protobuf-api.md#an-environment-in-the-launch-request)

## Local SSH connection multiplexer daemon

Built: `sortie mux start|status|stop` (`internal/vm/mux*.go`, `internal/cli/mux*.go`), Linux/macOS (off Windows).

## SSH-tunneled guest helper (`sortie-agent`)

Built (opt-in `SORTIE_AGENT`, off by default; `internal/agent`, `cmd/sortie-agent`): zero-dep Go SSH-stdio helper serving `ping`, `stats` (opt `nvidia-smi`), `inventory`, `machine`, `run_state`, `health`, `sync_inspect`. Covers `stats`, `inspect`, `health`, `sync`, `wait`, `reconcile --watch`, `ls --watch`, `supervisor`; `doctor` checks `SORTIE_MUX`/`SORTIE_AGENT`.

## Resident guest daemon for offline-resilient supervision

Built (opt-in `SORTIE_AGENT` + `SORTIE_AGENT_DAEMON=1`; `internal/agent`, `cmd/sortie-agent --daemon`/`--proxy`, `sortie agent status|events|metrics|stop`): `0600` Unix socket in `0700` dir (`flock`), enforces `--timeout`/`--ttl`/`--restart=on-failure` locally w/ persisted plans, 30m metric + 512-event ring buffers, symlink-safe `log_tail`, refuses stop w/ active plans (unless `--force`). Host `supervisor` fallback kept.

## Grok's own reason for a failed start

Built: `AttachBackgroundComposerLogs` (VM status/exit codes only, never raw output) + `initial_action_not_started` (field 7) in Grok launch diagnostics & non-boot prompt recovery. [Lab](../labs/grok-protobuf-api.md#what-sortie-could-use)

## A Grok VM without an agent

Unbuilt: `CreateBackgroundComposerPod` takes no prompt (no refusals/tokens), but `.proto` audit found only `CreateBackgroundComposerPod`, `AttachBackgroundComposerPod`, `CreateBackgroundComposerPodSnapshot`, `PreWarmPod` using `pod_id`—no delete/terminate RPC (would leak slots). `same_vm_machine_owner_bc_id` (field 126) still creates 2nd agent/turn; Sortie already shares VMs via SSH/tmux. [Lab](../labs/grok-protobuf-api.md#what-sortie-could-use)
