# Local service profile tests

Runs service profile scripts w/ real tools in disposable Linux containers. Prereqs: Python 3.10+, Docker at `/var/run/docker.sock`, pre-cached images.

```sh
python3 scripts/e2e/services.py
python3 scripts/e2e/services.py postgres --image postgres=postgres:18
```

Mounts profile RO, bypasses entrypoints, runs in fresh temp home on isolated loopback-only net (no egress/published ports) w/ fixture creds; removes containers + anon volumes on exit (on create timeout: `docker --host unix:///var/run/docker.sock inspect|rm -fv NAME`). Never pulls/installs; direct script tests only (no SSH/provisioning/CLI routing).

|Profile|Default cached image|Check|
|-|-|-|
|code-server|`codercom/code-server:latest`|Health endpoint|
|jupyter|`quay.io/jupyter/base-notebook:latest`|Status API w/ fixture token|
|ollama|`ollama/ollama:latest`|Model list API|
|playwright|`--image playwright=IMAGE`|Loopback TCP listener|
|postgres|`postgres:18`|Password-auth SQL + clean shutdown|
|ray|`rayproject/ray:latest`|Local Ray task result|
|redis|`redis:7`|Write/read key + clean shutdown|
|vllm|`--image vllm=IMAGE --model /path/in/image`|Nonempty model list API|

Override: `--image PROFILE=IMAGE`. Images need Bash + tools on `PATH` (code-server: `curl`; jupyter/vllm: `curl`, `jq`; postgres: `postgres` user, `initdb`, `psql`; redis: `redis-cli`; ray: Python+Ray, `ip`, `setpriv`, `unshare --keep-caps`, nested-namespace runtime; vllm: bundled model + default devices).

`--timeout SECONDS` overrides 90s/profile budget. Exit: 0 (≥1 pass, 0 fail), 1 (fail), 2 (all or named profile skipped).
