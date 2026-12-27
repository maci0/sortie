# RunPod GPU cloud

Run workloads on on-demand RunPod GPU pods over direct TCP SSH with zero-TOFU host-key pinning, cost accounting, and bang-for-the-buck GPU ranking.

```sh
export RUNPOD_API_KEY=rpa_...
sortie gpus --workload llm --min-vram 24 --available
sortie doctor --backend=runpod --profile=shell
sortie run --backend=runpod --gpu=auto --name gpu1 -d shell
sortie usage gpu1
sortie ssh gpu1
```

## Authentication and direct SSH

RunPod uses REST API v2 (`https://api.runpod.io/v2`) authenticated with `RUNPOD_API_KEY` (falling back to `~/.runpod/config.toml` when unset; sent via `Authorization: Bearer` with same-host HTTPS redirect guard via `httpguard`; API keys and `rpa_...` tokens are redacted from launch and API errors).

Authorize an unencrypted SSH file key (`SORTIE_SSH_KEY` or `~/.ssh/id_ed25519`) or a non-certificate ssh-agent key. The private key never leaves the host, and RunPod account SSH keys are not overwritten.

During launch, Sortie:

1. Creates pod `sortie-<ID>` with `ports: ["22/tcp"]`, `NVIDIA_DRIVER_CAPABILITIES=all`, `env.PUBLIC_KEY` (derived via `vm.UsablePubKey`), and server-side `stopAt` when `--ttl` is set. On `--gpu=auto`, transient capacity errors fall through to the next ranked available GPU; account GPU/spend limits fail immediately without retrying.
2. Persists the pod ID, GPU metadata, and hourly rate before polling so Ctrl-C rollback always deletes the pod.
3. Polls until the pod reaches `RUNNING` with a direct TCP SSH endpoint (fails fast and replaces stuck pods after 8m or NAT-only proxy hosts after 30s).
4. Fetches `/etc/ssh/ssh_host_*_key.pub` (ed25519, ecdsa, or rsa) via authenticated `POST /v2/pods/{id}/exec` over TLS, pins `host_key` in the session (`TransportSSH`, replacing `~/.ssh/known_hosts`), and runs a `libcuda.so.1` `cuInit(0)` health check on NVIDIA pods (deleting and retrying broken hosts automatically).

## GPU discovery and bang-for-the-buck selection

Compare live pricing and value metrics without provisioning:

```sh
sortie gpus [--cloud all|secure|community] [--count N] [--min-vram GB] \
  [--max-price USD] [--available] [--workload tflops|blender|fp32|llm|training|balanced|vram] \
  [--sort value|price|vram|vram-per-dollar|tflops-per-dollar|fp32-per-dollar|bw-per-dollar|blender-per-dollar] \
  [--limit N]
```

With `RUNPOD_API_KEY` (or `~/.runpod/config.toml`), `sortie gpus` queries `GET /v2/catalog/gpus?include=AVAILABILITY&product=POD` (`source=runpod-v2`). Without a key, it falls back to public `https://api.runpod.io/graphql` (`gpuTypes`, `source=runpod-graphql`).

Each GPU is scored from real hardware/benchmark performance per dollar: dense FP16/BF16 Tensor `TFLOPS/$`, `FP32 TFLOPS/$`, Blender OpenData Cycles median score (`opendata.blender.org`) per dollar (`BLND/$`), memory bandwidth `GB/s/$`, and `VRAM/$`:

| Workload | Primary perf metric / weights |
| --- | --- |
| `tflops` *(default)* | 100% FP16/BF16 Tensor `TFLOPS/$` |
| `blender` | 100% Blender OpenData Cycles score / `$` |
| `fp32` | 100% FP32 vector `TFLOPS/$` |
| `llm` | 50% `GB/s/$`, 35% `VRAM/$`, 15% `TFLOPS/$` |
| `training` | 85% `TFLOPS/$`, 15% `GB/s/$` |
| `balanced` | 50% `TFLOPS/$`, 30% `GB/s/$`, 20% `VRAM/$` |
| `vram` | 100% `VRAM/$` |

`sortie run --backend=runpod --gpu=SPEC` uses the same ranker over available GPUs:

- `auto` *(default)*: highest-ranked available GPU using `--runpod-opt=sort=...` (default `value`) and `--runpod-opt=workload=...` (default `tflops`).
- `best-value`, `cheapest`, `best-vram`: rank by `value`, `price`, or `vram-per-dollar`.
- Model ID or alias: exact RunPod ID/display name or unambiguous normalized substring (e.g. `RTX 4090`, `L40S`, `A100 SXM`).

## Launch options, environment, and configuration

Pass RunPod flags before `PROFILE`:

| Flag | Env var | `config.yaml` / `sortie.yaml` | Default / notes |
| --- | --- | --- | --- |
| `--gpu=SPEC` | `SORTIE_RUNPOD_GPU` | `gpu` | `auto` (or `best-value`, `cheapest`, `best-vram`, model ID/alias) |
| `--gpu-count=N` | `SORTIE_RUNPOD_GPU_COUNT` | `gpu_count` | `1` (1–8) |
| `--runpod-cloud=TIER` | `SORTIE_RUNPOD_CLOUD` | `runpod_cloud` | `secure` (default) or `community` |
| `--runpod-image=REF` | `SORTIE_RUNPOD_IMAGE` | `runpod_image` | `runpod/pytorch:1.0.2-cu1281-torch280-ubuntu2404` |
| `--runpod-opt=KEY=VALUE` | — | `runpod_opt` *(Compose)* | repeatable; see keys below |

Supported `--runpod-opt` keys:

- `disk`: container disk in GB (`10`–`2000`, default `40`).
- `volume`: persistent `/workspace` volume in GB (`0` or `10`–`4000`).
- `datacenter`: comma-separated datacenter IDs (e.g. `US-TX-3,EU-RO-1`).
- `min-vram`: minimum per-GPU VRAM in GB.
- `min-vcpu`: minimum host vCPUs per GPU (`1`–`4096`).
- `min-ram`: minimum host system RAM per GPU in GB (`1`–`65536`).
- `max-price`: maximum total hourly USD for `--gpu-count` GPUs.
- `workload`: `tflops`, `blender`, `fp32`, `llm`, `training`, `balanced`, or `vram`.
- `sort`: `value`, `price`, `vram`, `vram-per-dollar`, `tflops-per-dollar`, `fp32-per-dollar`, `bw-per-dollar`, or `blender-per-dollar`.
- `cuda`: minimum CUDA version `major.minor` (e.g. `12.4`).
- `template`: RunPod template ID (omits the default image unless `--runpod-image` is set).
- `network-volume`: `VOL_ID[:/mount/path]` (default mount `/workspace`).

Save reusable defaults in a [backend context](../setup/README.md) or [Compose manifest](../fleet/README.md#compose). Never put secrets in `--runpod-opt`; use `--env-file` or `-e NAME` (uploaded over SSH, mode `0600`).

## Lifecycle, billing, and cost guardrails

- **Inspect:** `sortie inspect ID` and `sortie ps -o json` report `gpu`, `gpu_count`, and `cost_per_hour`.
- **Pause:** `sortie pause ID` calls `POST /v2/pods/{id}/action` (`{"action":"stop"}`), halting GPU compute billing while keeping container/volume disk and closing the active local budget interval.
- **Resume:** `sortie resume ID` calls `POST /v2/pods/{id}/action` (`{"action":"start"}`), waits for direct SSH, refreshes the dynamic public IP/port and pinned host key via `/exec`, and reopens the budget interval.
- **Usage:** `sortie usage [--watch] [ID | --all]` queries `/v2/billing/pods` for exact USD spend (`source=runpod-billing`) or falls back to a live uptime estimate (`source=runpod-estimate`), showing hourly rate, GPU/disk breakdown, billed seconds, and account balance (`GET /v2/billing/balance`).
- **Remove:** copy outputs with `sortie cp` first, preview with `sortie rm --dry-run ID`, then run `sortie rm ID`. Sortie saves a final usage/cost event to `events/` (surviving removal) before calling `DELETE /v2/pods/{id}` to stop all billing.
- **Budget guardrails:** `sortie budget --daily-usd USD` enforces a hard UTC-day spend limit alongside `--daily-hours` and `--max-active` ([budgets](../fleet/budget.md)).
- **Diagnostics:** `sortie doctor --backend=runpod --profile=shell` verifies `RUNPOD_API_KEY`, usable SSH key, account balance and billing mode (`GET /v2/billing/balance`), active GPU count and hourly spend-rate limit (`GET /v2/account/limits`), and warns on untracked `sortie-*` pods (`GET /v2/pods`).
