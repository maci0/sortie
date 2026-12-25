# Compose profile examples

Each manifest targets one workload on an existing SSH worker. From the repo root, preview the manifest you want:

```sh
sortie help compose
sortie help profile buildkit
sortie compose --file examples/buildkit.yaml config
```

Replace `worker.example.invalid` with your SSH target before applying. See the [profile reference](../docs/profiles/README.md) for prerequisites and port forwarding. Stage workspace files on the worker before running BuildKit, Dev Container or Ray. Review Dev Container config and its Compose files for port bindings and lifecycle commands.

Four manifests reference `../sortie-example-env/`. Create it outside the checkout with owner-only permissions and one literal `NAME=VALUE` line per setting:

| File | Setting |
| --- | --- |
| `code-server.env` | `PASSWORD` for code-server |
| `jupyter.env` | `JUPYTER_TOKEN` for JupyterLab |
| `postgres.env` | `POSTGRES_PASSWORD` for PostgreSQL |
| `vllm.env` | `VLLM_MODEL` with an existing worker model path |

Compose resolves paths from the invoking directory and requires these files even for preview. Keep secrets in those private files; use `sortie port` for loopback listeners over SSH.
