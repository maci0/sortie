# Backend contexts

Set launch defaults and named backend contexts in `~/.config/sortie/config.yaml` or, if `XDG_CONFIG_HOME` is set, `$XDG_CONFIG_HOME/sortie/config.yaml`.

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

- `sortie context ls` lists contexts and marks the current one with `*`.
- `sortie context show [NAME]` displays saved settings and inherited defaults for the active or named context.
- `sortie context use NAME` saves your selection. To use only `defaults`, remove
  `current_context` from the file.

Each launch uses the first nonempty value per setting, in order.

1. Explicit launch flags or the equivalent Compose service fields.
2. `SORTIE_BACKEND`, `SORTIE_HOST`, `SORTIE_PROVIDER`, `SORTIE_RUNPOD_GPU`, `SORTIE_RUNPOD_GPU_COUNT`, `SORTIE_RUNPOD_CLOUD`, and `SORTIE_RUNPOD_IMAGE` (`RUNPOD_API_KEY` authenticates RunPod API calls).
3. Settings in the active context.
4. The YAML `defaults` mapping.
5. The built-in backend default, `grok`.

A host default applies to SSH, a provider default applies to the external
provider backend, and `gpu`, `gpu_count`, `runpod_cloud`, and `runpod_image`
apply to [RunPod](../backend/runpod.md) (Compose `sortie.yaml` services also
accept `runpod_opt`). `context show` reports saved configuration before
environment and flag overrides. Existing sessions keep their recorded backend.

## Local configuration commands

Both commands read only the local settings above.

- `sortie config validate` accepts a missing file (built-in defaults). Invalid YAML, unknown settings or an undefined active context fail before launch.
- `sortie config view` prints normalized YAML before environment or launch flag overrides.

`sortie -o json config validate` and `sortie -o json config view` return `path`, `exists`, `valid` and `config`. For `config`, validation returns null and view returns normalized settings. Errors use Sortie’s JSON error envelope.

`sortie config [--file PATH]` previews a Compose manifest, as does `sortie compose [--file PATH] config`.

[Documentation](../README.md) · [Shell completion](completion.md) · [Diagnostics and cache](diagnostics.md)
