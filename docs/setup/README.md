# Backend contexts

Config file: `~/.config/sortie/config.yaml` or `$XDG_CONFIG_HOME/sortie/config.yaml`.

```yaml
defaults:
  backend: grok
current_context: lab
contexts:
  lab:
    backend: ssh
    host: builder@lab.example
  fleet:
    backend: provider
    provider: fleet
  gpu:
    backend: runpod
    gpu: auto
    gpu_count: 1
    runpod_cloud: secure
    runpod_image: runpod/pytorch:1.0.2-cu1281-torch280-ubuntu2404
```

- `sortie context ls`: lists contexts (`*` = current).
- `sortie context show [NAME]`: saved settings + inherited defaults (pre-env/flag overrides).
- `sortie context use NAME`: saves selection (remove `current_context` to use `defaults` only).

Precedence (first nonempty per setting):
1. Launch flags / Compose service fields
2. `SORTIE_BACKEND`, `SORTIE_HOST`, `SORTIE_PROVIDER`, `SORTIE_RUNPOD_GPU`, `SORTIE_RUNPOD_GPU_COUNT`, `SORTIE_RUNPOD_CLOUD`, `SORTIE_RUNPOD_IMAGE` (`RUNPOD_API_KEY` authenticates RunPod API)
3. Active context
4. YAML `defaults`
5. Built-in `grok`

Scope: `host`→SSH, `provider`→external provider, `gpu`/`gpu_count`/`runpod_cloud`/`runpod_image`→[RunPod](../backend/runpod.md) (Compose also accepts `runpod_opt`). Existing sessions keep recorded backend.

## Local configuration commands

Read local settings only:
- `sortie config validate`: missing file OK (built-in defaults); invalid YAML, unknown keys, undefined active context fail pre-launch.
- `sortie config view`: normalized YAML pre-env/flag overrides.

`-o json`: returns `path`, `exists`, `valid`, `config` (`null` for validate, normalized settings for view); errors use JSON error envelope.

`sortie config [--file PATH]` ≡ `sortie compose [--file PATH] config` (Compose preview).

[Documentation](../README.md) · [Shell completion](completion.md) · [Diagnostics and cache](diagnostics.md)
