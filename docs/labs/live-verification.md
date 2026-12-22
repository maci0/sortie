# Live verification, 12 December 2026

The [live matrix](../testing/README.md) used the working-tree CLI and isolated state per case. Grok used a clean checkout of pushed revision `6c6ecfb` and the current smoke script.

| Case | Observed result |
| --- | --- |
| Grok with ntfy | The smoke script printed its completion marker and exited 0. Sortie saved the log and removed the session. |
| SSH to localhost | FFmpeg used Vulkan on an AMD Radeon RX 7900 XTX to scale 120 frames from 1280×720 to 640×360. It exited 0 and Sortie removed the session. |
| Antigravity with ntfy | The agent declined SSH setup. Interrupting the launch triggered rollback. The local tmux session and saved record were gone. Remote termination was not independently verified. |

GitRef requires a private origin; this checkout's is public. The launcher lacked Tailscale and an external provider executable. A separate private GitHub repository accepted a temporary ref with a synthetic address. Sortie read its commit message and deleted the ref. A second API check found zero matching refs. That first check exercised the launcher side only.

A follow-up used the Grok cloud CLI in a clean private checkout. The cloud agent published an empty commit carrying a synthetic address under a unique `refs/sortie/` ref. Sortie’s `GitRefRendezvous.WaitAddress` returned the expected value and deleted the ref. GitHub reported zero matching refs, and Grok reported the task finished. The synthetic payload tested address delivery without opening an SSH session.

Grok reported no nonempty `TS_AUTHKEY` for that environment. The [private Tailnet test](../rendezvous/tailnet.md#verification) passed with two ephemeral Tailscale clients. A Grok-to-launcher Tailnet run still requires the configured runtime secret and a launcher on the same tailnet.

## Reboot recovery

A disposable Linux KVM guest launched a 90-second sleep over SSH with a 16-second TTL. The worker ran outside the guest. After reboot with persistent state, the guest reported the same session pending. Its init script ran `sortie supervisor start` and the monitor resumed. After the deadline, the monitor list, session list and worker session directory were empty.

The first image failed to install BusyBox applets before launch. The corrected image passed. The generated Linux user unit passed `systemd-analyze --user verify` and offline enable and disable checks in a temporary home. A separate [two-boot systemd test](../testing/login.md) verified automatic startup at login. The monitor cleared a seeded plan for an absent session.

## Release and integration checks

- Linux amd64 upgraded from 0.18.0 to 0.19.0 in a temporary directory. Both downloads matched the published checksums. The upgraded executable matched the 0.19.0 download byte for byte.
- On macOS arm64 the checksum-verified 0.19.0 release passed `--version`, `--help` and `schema` with isolated state.
- The [external provider fixture](../testing/provider.md) exercised real loopback SSH, workload execution, release and rollback. The [Nomad SSH fixture](../testing/nomad.md) verified mTLS, ACL enforcement, registration, batch execution and cleanup.
- [Service checks](../testing/services.md) covered PostgreSQL queries, Redis writes and reads, code-server health and Ollama model listing in isolated containers. Two Ollama launches timed out while Docker was creating containers. Both late fixtures were removed and the retry passed. Local Python environments verified JupyterLab status, Playwright server startup and a Ray task returning 42 inside a loopback-only namespace.

## NVIDIA GB10

The Sortie Manager collector sampled each Spark host twice over SSH. Both second samples showed 0% utilization and 50 °C. Neither reported dedicated VRAM usage or capacity. Sortie Manager tests replayed the Spark2 sample (0%, 50 °C) and verified that missing VRAM stays unavailable in the readout, chart and stored history.

Spark1 ran the [vLLM profile](../profiles/vllm.md) in a disposable, network-isolated ARM64 container with GPU access. vLLM 0.26.0 served cached Qwen2.5-0.5B-Instruct weights mounted read-only. A test wrapper appended `--gpu-memory-utilization 0.08 --max-model-len 1024 --enforce-eager --max-num-seqs 2` to limit resource use. These are test settings. The loopback API listed the model and generated five completion tokens from one prompt token. The container was removed.

The [experimental Nomad plugin](../testing/spark-nomad.md) assigned the GB10 and reported live utilization, temperature and power. Unsupported framebuffer, BAR1 and ECC readings were absent.
