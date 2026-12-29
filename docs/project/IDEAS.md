# Ideas

## GitHub API access for Gauntlet workers

Deferred forwarding the host's GitHub token over SSH for API-needing jobs (workers would inherit its permissions). [Gauntlet](../profiles/gauntlet.md) copies Git author identity and microagent config while keeping the token on the host.

## Launcher-generated tailcat key

Deferred generating the VM's tailcat key locally to know its address before boot without rendezvous. [tailcat](../rendezvous/tailcat.md) keeps the launcher's key local and sends only an address; the proposed Grok boot terminal would store a private key with Cursor, violating the SSH-only secrets rule. [Lab report](../labs/address-discovery-and-profile-e2e.md#address-discovery-without-ntfy)

## Grok dashboard calls

`TriggerEnvironmentBuild` is called best-effort after `install` updates in `internal/backend/grokenv.go`. Not built: setting `TS_AUTHKEY` via `DashboardService/CreateBackgroundComposerSecretBatch` for `--rendezvous=tailnet`. Both work with the grok CLI login but are undocumented. [Dashboard API lab](../labs/grok-dashboard-api.md)

## Keep or hold a Grok VM without an agent turn

Implemented via `grok.Wake` (`ReadMachineTextFile` on `/proc/uptime`) and opt-in `sortie run --backend=grok --no-hold` (ends the agent turn once SSH is up, pausing `--rendezvous=boot` agents with `PauseBackgroundComposer` when no `--message` is given, avoiding hold tokens/refusals). `sortie keepalive --no-turn` polls every 5m by default on an online host, and explicit SSH dials auto-wake suspended Grok VMs once (`vm.WithWake`). 5m and 10m reads held working and idle VMs awake for 4h (`GetMachine` alone did not); untested beyond 4h or >10m intervals. [Sidebar and machine API lab](../labs/grok-sidebar-api.md#idle-vm)

## Keep a Grok VM awake from inside, without its agent

Not built. Grok's API needs the Grok login, which must not be on a VM. Tested: local work, outbound `curl`, and reading `/proc/uptime` on the VM did not keep it awake (`work-none` paused 14.9 min after start), while a background `wait.sh` started by the agent held the VM for 4 hours (`bg`). [Idle VM](../labs/grok-sidebar-api.md#idle-vm)

## Grok environment for one launch

Decided against after testing: `environment_json_override` starts SSH at boot without touching personal Grok env (7/7 trials ready in 13.0–18.7 s), but boots the default image without `install`/snapshots. Only a first-ever repo launch loses nothing (vs 36–109 s agent setup), not worth a second launch path unless Grok preserves snapshots with overrides. [Protobuf lab](../labs/grok-protobuf-api.md#an-environment-in-the-launch-request)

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

## Shared storage across preemptible VMs

Not built or tested. Goal: one filesystem pooled from VM disks (Grok: ~246 GiB free ext4 each, [benchmarks](../labs/vm-benchmarks.md)), with node count and per-path copy count changeable at runtime. Same split as [k0s on Grok](../labs/grok-tailscale-kubernetes.md): control plane on a durable host, workers on VMs over the Headscale tailnet.

- Rejected: Garage. `replication_factor` is cluster-wide; changing it needs full shutdown, layout deletion and rebalance ([configuration reference](https://garagehq.deuxfleurs.fr/documentation/reference-manual/configuration/)), and permanent node loss needs manual `garage layout` changes. Ceph: `cephadm` needs systemd (Grok PID 1 is `tini`); Rook puts Kubernetes in the storage path.
- Candidate: MooseFS. `mfsmaster` (metadata in RAM) and `mfsmetalogger` on durable hosts; `mfschunkserver` (foreground under `tini`) and `mfsmount` (`/dev/fuse` is open) on VMs. Per-path goals or storage classes set copy counts; a class placing one copy on a durable-labelled chunkserver keeps a copy off the VMs. A lost chunkserver's chunks re-replicate without layout steps. Community edition: one master, manual metalogger promotion; automatic failover is Pro only.
- Without a single head node: SeaweedFS, three raft masters on durable hosts, per-collection replication changeable live, S3 and FUSE. Repair runs from the master's periodic maintenance script, not on loss.
- Costs: VMs lack direct UDP to each other, so chunk traffic between them crosses the relay; copies on a home chunkserver cap writes at the home uplink. A ~15m idle suspend triggers re-replication, then trimming on return; hold-mode keepalive avoids it. An offline master stalls the filesystem; back up its metadata.
- Open: MooseFS ports (9420 chunkservers, 9421 clients, 9422 chunkserver data), storage-class syntax and replication-delay options come from MooseFS documentation, unverified here. Delivery: a profile script (preferred) or a k0s DaemonSet on preemptible workers.
