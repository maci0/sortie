# Local service profile tests

Run the service profile scripts with real tools in disposable containers on
Linux. The runner needs Python 3.10+, a Docker daemon at
`/var/run/docker.sock`, and images already cached on that daemon.

```sh
python3 scripts/e2e/services.py
python3 scripts/e2e/services.py postgres --image postgres=postgres:18
```

Mounts each profile script read-only, bypasses image entrypoints, and runs in a fresh temp home on an isolated loopback-only network (no egress/published ports) with fixture credentials, removing containers and anonymous volumes on exit (if Docker creation times out, inspect/remove the printed name via `docker --host unix:///var/run/docker.sock inspect|rm -fv NAME`). Never pulls images or installs tools; tests profile scripts directly (excludes SSH, provisioning, CLI routing).

| Profile | Default cached image | Check |
| --- | --- | --- |
| code-server | `codercom/code-server:latest` | Health endpoint |
| jupyter | `quay.io/jupyter/base-notebook:latest` | Status API with the fixture token |
| ollama | `ollama/ollama:latest` | Model listing API |
| playwright | Supply `--image playwright=IMAGE` | Loopback TCP listener |
| postgres | `postgres:18` | Password-authenticated SQL query and clean shutdown |
| ray | `rayproject/ray:latest` | Local Ray task returns a result |
| redis | `redis:7` | Write and read a key, then shut down cleanly |
| vllm | Supply `--image vllm=IMAGE --model /path/in/image` | Nonempty model listing API |

Override cached images via `--image PROFILE=IMAGE`. Images need Bash and profile tools on `PATH` (code-server: `curl`; jupyter/vllm: `curl`, `jq`; postgres: `postgres` user, `initdb`, `psql`; redis: `redis-cli`; ray: Python+Ray, `ip`, `setpriv`, `unshare --keep-caps`, nested-namespace runtime; vllm: bundled model and default devices).

`--timeout SECONDS` overrides the 90s per-profile budget. Exit codes: 0 (≥1 pass, 0 fail), 1 (failure), 2 (all skipped or named profile skipped).
