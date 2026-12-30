# Compose profile examples

One workload per manifest on an existing SSH worker. Preview from repo root:

```sh
sortie help compose
sortie help profile buildkit
sortie compose --file examples/buildkit.yaml config
```

Replace `worker.example.invalid` with your SSH target. See [profile reference](../docs/profiles/README.md) (prerequisites, port forwarding). Stage workspace files on worker before BuildKit/Dev Container/Ray; review Dev Container config + Compose files for port bindings and lifecycle commands.

Four manifests use `../sortie-example-env/` (create outside checkout, owner-only perms, literal `NAME=VALUE` lines):

| File | Setting |
| --- | --- |
| `code-server.env` | `PASSWORD` (code-server) |
| `jupyter.env` | `JUPYTER_TOKEN` (JupyterLab) |
| `postgres.env` | `POSTGRES_PASSWORD` (PostgreSQL) |
| `vllm.env` | `VLLM_MODEL` (existing worker model path) |

Compose resolves paths from CWD and requires these files even for preview. Keep secrets in private files; forward loopback listeners via `sortie port`.
