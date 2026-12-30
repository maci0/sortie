# RunPod GPU cloud

On-demand RunPod GPU pods: direct TCP SSH, zero-TOFU host-key pinning, cost accounting, value GPU ranking.

```sh
export RUNPOD_API_KEY=rpa_...
sortie gpus --workload llm --min-vram 24 --available
sortie doctor --backend=runpod --profile=shell
sortie run --backend=runpod --gpu=auto --name gpu1 -d shell
sortie usage gpu1
sortie ssh gpu1
```

## Authentication and direct SSH

REST v2 (`https://api.runpod.io/v2`), `RUNPOD_API_KEY` (fallback `~/.runpod/config.toml`), `Authorization: Bearer`, same-host HTTPS redirect guard (`httpguard`); keys/`rpa_...` redacted from errors.

SSH: unencrypted file key (`SORTIE_SSH_KEY`/`~/.ssh/id_ed25519`) or non-cert ssh-agent key. Private key stays on host; account SSH keys untouched.

Launch:
1. Create `sortie-<ID>`: `ports: ["22/tcp"]`, `NVIDIA_DRIVER_CAPABILITIES=all`, `env.PUBLIC_KEY` (`vm.UsablePubKey`), server-side `stopAt` (`--ttl`). `--gpu=auto`: transient capacity errors fall through to next ranked GPU; account GPU/spend limits fail immediately.
2. Persist pod ID, GPU metadata, hourly rate pre-poll (Ctrl-C rollback deletes pod).
3. Poll until `RUNNING` + direct TCP SSH (fail/replace stuck >8m, NAT-only proxy >30s).
4. Fetch `/etc/ssh/ssh_host_*_key.pub` (ed25519/ecdsa/rsa) via TLS `POST /v2/pods/{id}/exec`, pin `host_key` (`TransportSSH`, replacing `~/.ssh/known_hosts`), run `libcuda.so.1` `cuInit(0)` on NVIDIA pods (auto-delete/retry broken hosts).

## GPU discovery and bang-for-the-buck selection

```sh
sortie gpus [--cloud all|secure|community] [--count N] [--min-vram GB] \
  [--max-price USD] [--available] [--workload tflops|blender|fp32|llm|training|balanced|vram] \
  [--sort value|price|vram|vram-per-dollar|tflops-per-dollar|fp32-per-dollar|bw-per-dollar|blender-per-dollar] \
  [--limit N]
```

With key: `GET /v2/catalog/gpus?include=AVAILABILITY&product=POD` (`source=runpod-v2`); without: public `https://api.runpod.io/graphql` (`gpuTypes`, `source=runpod-graphql`).

Metrics/`$`: dense FP16/BF16 Tensor `TFLOPS/$`, `FP32 TFLOPS/$`, Blender OpenData Cycles median (`opendata.blender.org`) `BLND/$`, mem BW `GB/s/$`, `VRAM/$`.

|Workload|Weights|
|-|-|
|`tflops` *(def.)*|100% FP16/BF16 Tensor `TFLOPS/$`|
|`blender`|100% Blender OpenData Cycles/`$`|
|`fp32`|100% FP32 vector `TFLOPS/$`|
|`llm`|50% `GB/s/$`, 35% `VRAM/$`, 15% `TFLOPS/$`|
|`training`|85% `TFLOPS/$`, 15% `GB/s/$`|
|`balanced`|50% `TFLOPS/$`, 30% `GB/s/$`, 20% `VRAM/$`|
|`vram`|100% `VRAM/$`|

`--gpu=SPEC`: `auto` *(def.)*: highest-ranked available GPU (`--runpod-opt=sort` def. `value`, `workload` def. `tflops`); `best-value`/`cheapest`/`best-vram` (`value`/`price`/`vram-per-dollar`); exact RunPod ID/display name/unambiguous normalized substring (e.g. `RTX 4090`, `L40S`, `A100 SXM`).

## Launch options, environment, and configuration

Pre-`PROFILE` flags:

|Flag|Env|YAML|Default/notes|
|-|-|-|-|
|`--gpu=SPEC`|`SORTIE_RUNPOD_GPU`|`gpu`|`auto` (`best-value`/`cheapest`/`best-vram`/ID/alias)|
|`--gpu-count=N`|`SORTIE_RUNPOD_GPU_COUNT`|`gpu_count`|`1` (1-8)|
|`--runpod-cloud=TIER`|`SORTIE_RUNPOD_CLOUD`|`runpod_cloud`|`secure` (def.) or `community`|
|`--runpod-image=REF`|`SORTIE_RUNPOD_IMAGE`|`runpod_image`|`runpod/pytorch:1.0.2-cu1281-torch280-ubuntu2404`|
|`--runpod-opt=KEY=VALUE`|—|`runpod_opt` *(Compose)*|repeatable|

`--runpod-opt`: `disk` (10-2000GB, def. `40`), `volume` (persistent `/workspace`, `0` or 10-4000GB), `datacenter` (CSV IDs, e.g. `US-TX-3,EU-RO-1`), `min-vram` (GB/GPU), `min-vcpu` (1-4096/GPU), `min-ram` (1-65536GB/GPU), `max-price` (total hourly USD for `--gpu-count`), `workload` (`tflops|blender|fp32|llm|training|balanced|vram`), `sort` (`value|price|vram|vram-per-dollar|tflops-per-dollar|fp32-per-dollar|bw-per-dollar|blender-per-dollar`), `cuda` (`major.minor`, e.g. `12.4`), `template` (RunPod template ID; omits default image unless `--runpod-image` set), `network-volume` (`VOL_ID[:/mount/path]`, def. `/workspace`).

Defaults: [context](../setup/README.md) or [Compose](../fleet/README.md#compose). No secrets in `--runpod-opt`; use `--env-file`/`-e NAME` (SSH upload, `0600`).

## Lifecycle, billing, and cost guardrails

- `inspect`/`ps -o json`: `gpu`, `gpu_count`, `cost_per_hour`.
- `pause`: `POST /v2/pods/{id}/action` (`{"action":"stop"}`); stops GPU billing, keeps disk/volume, closes budget interval.
- `resume`: `POST /v2/pods/{id}/action` (`{"action":"start"}`); waits direct SSH, refreshes IP/port + `/exec` host key, reopens budget interval.
- `usage [--watch] [ID | --all]`: `/v2/billing/pods` (`source=runpod-billing`) or uptime fallback (`source=runpod-estimate`); hourly rate, GPU/disk split, billed seconds, balance (`GET /v2/billing/balance`).
- `rm`: `sortie cp` first, `rm --dry-run ID`, `rm ID`; saves final cost event to `events/` (survives `rm`) before `DELETE /v2/pods/{id}`.
- Budget: `sortie budget --daily-usd USD` hard UTC-day cap w/ `--daily-hours`, `--max-active` ([budgets](../fleet/budget.md)).
- `doctor --backend=runpod --profile=shell`: checks `RUNPOD_API_KEY`, SSH key, balance/billing mode (`GET /v2/billing/balance`), GPU/spend-rate limits (`GET /v2/account/limits`), warns untracked `sortie-*` pods (`GET /v2/pods`).
