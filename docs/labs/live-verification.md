# Live verification, 12 December 2026

[Live matrix](../testing/README.md) ran the working-tree CLI with isolated per-case state (Grok on clean pushed commit `6c6ecfb` + smoke script).

| Case | Observed result |
| --- | --- |
| Grok with ntfy | Smoke script printed completion marker, exited 0; log saved, session removed. |
| SSH to localhost | FFmpeg + Vulkan on AMD Radeon RX 7900 XTX scaled 120 frames (1280×720 → 640×360), exited 0; session removed. |
| Antigravity with ntfy | Agent declined SSH setup; interrupt triggered rollback (local tmux + record removed; remote termination unverified). |

**GitRef:** This checkout's origin is public and the launcher lacked Tailscale and an external provider. A separate private GitHub repo verified launcher-side read/delete (0 refs remained); a Grok cloud CLI follow-up in a clean private checkout pushed a synthetic empty commit under `refs/sortie/`, read and deleted by `GitRefRendezvous.WaitAddress` (0 refs remained, Grok finished; SSH untested in that payload).

**Tailnet:** Grok had no nonempty `TS_AUTHKEY`. [Private Tailnet test](../rendezvous/tailnet.md#verification) passed with two ephemeral clients; Grok-to-launcher Tailnet still needs the secret and a tailnet launcher.

## Reboot recovery

Disposable Linux KVM guest launched a 90s SSH sleep with 16s TTL against an external worker. After reboot (persistent state), the guest saw the pending session, init ran `sortie supervisor start`, and after the deadline monitor list, session list, and worker dir were empty (1st image failed from missing BusyBox applets; fixed image passed). Generated Linux user unit passed `systemd-analyze --user verify` and offline enable/disable checks; a separate [two-boot systemd test](../testing/login.md) verified login startup cleared a seeded absent-session plan.

## Release and integration checks

- Linux amd64 self-updated 0.18.0 → 0.19.0 in a temp dir (both checksum-verified; upgraded binary byte-identical to 0.19.0).
- macOS arm64 checksum-verified 0.19.0 passed `--version`, `--help`, `schema` with isolated state.
- [External provider fixture](../testing/provider.md) verified loopback SSH, execution, release, rollback; [Nomad SSH fixture](../testing/nomad.md) verified mTLS, ACLs, registration, batch execution, cleanup.
- [Service checks](../testing/services.md) verified PostgreSQL, Redis, code-server, and Ollama in isolated containers (2 Ollama creations timed out, late fixtures cleaned, retry passed); local Python verified JupyterLab, Playwright, and Ray (returned 42 in loopback-only namespace).

## NVIDIA GB10

Sortie Manager sampled both Spark hosts twice over SSH (2nd samples: 0% util, 50 °C, no dedicated VRAM); manager tests replayed Spark2 verifying missing VRAM stays unavailable in readout, chart, and history.

Spark1 ran [vLLM](../profiles/vllm.md) (vLLM 0.26.0, read-only cached Qwen2.5-0.5B-Instruct, test wrapper flags `--gpu-memory-utilization 0.08 --max-model-len 1024 --enforce-eager --max-num-seqs 2`) in a disposable network-isolated ARM64 GPU container: listed model, generated 5 completion tokens from 1 prompt token, then removed.

[Experimental Nomad plugin](../testing/spark-nomad.md) assigned GB10 and reported util, temperature, and power (unsupported framebuffer, BAR1, ECC absent).
