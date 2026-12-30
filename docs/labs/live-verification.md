# Live verification, 12 December 2026

[Live matrix](../testing/README.md): working-tree CLI, isolated per-case state (Grok on clean pushed `6c6ecfb` + smoke script):
- **Grok + ntfy:** smoke printed marker, exit 0; log saved, session removed.
- **SSH localhost:** FFmpeg + Vulkan on AMD Radeon RX 7900 XTX scaled 120 frames (1280×720→640×360), exit 0; removed.
- **Antigravity + ntfy:** agent declined SSH; interrupt rolled back (local tmux+record removed; remote termination unverified).
- **GitRef:** origin public, launcher lacked Tailscale/ext provider. Separate private repo verified launcher read/delete (0 refs left); Grok CLI follow-up in clean private checkout pushed empty commit under `refs/sortie/`, read+deleted by `GitRefRendezvous.WaitAddress` (0 refs, Grok finished; SSH untested in payload).
- **Tailnet:** no nonempty `TS_AUTHKEY` on Grok. [Private Tailnet test](../rendezvous/tailnet.md#verification) passed (2 ephemeral clients); Grok→launcher still needs secret + tailnet launcher.

## Reboot recovery

Disposable Linux KVM guest launched 90 s SSH sleep (16 s TTL) vs ext worker. Post-reboot (persistent state): saw pending session, init ran `sortie supervisor start`; post-deadline monitor/session/worker dir empty (1st image failed missing BusyBox applets; fixed passed). Linux user unit passed `systemd-analyze --user verify` + offline enable/disable; [two-boot systemd test](../testing/login.md) cleared seeded absent-session plan at login.

## Release and integration checks

- Linux amd64 self-updated 0.18.0→0.19.0 in temp dir (both checksum-verified; byte-identical to 0.19.0).
- macOS arm64 checksum-verified 0.19.0 passed `--version`, `--help`, `schema` (isolated state).
- [Ext provider fixture](../testing/provider.md): loopback SSH, exec, release, rollback. [Nomad SSH fixture](../testing/nomad.md): mTLS, ACLs, registration, batch exec, cleanup.
- [Service checks](../testing/services.md): PostgreSQL, Redis, code-server, Ollama in isolated containers (2 Ollama timed out, late fixtures cleaned, retry passed); local Python: JupyterLab, Playwright, Ray (returned 42 in loopback-only ns).

## NVIDIA GB10

Sortie Manager sampled both Spark hosts 2× over SSH (2nd: 0% util, 50 °C, no dedicated VRAM); replay of Spark2 verified missing VRAM stays unavailable in readout/chart/history. Spark1 ran [vLLM](../profiles/vllm.md) (vLLM 0.26.0, RO cached Qwen2.5-0.5B-Instruct, test wrapper flags `--gpu-memory-utilization 0.08 --max-model-len 1024 --enforce-eager --max-num-seqs 2`) in disposable net-isolated ARM64 GPU container: listed model, generated 5 completion tokens from 1 prompt token, removed. [Experimental Nomad plugin](../testing/spark-nomad.md) assigned GB10, reported util/temp/power (unsupported framebuffer/BAR1/ECC absent).
