# Choose a profile

[Backend](../backend/README.md) = machine; profile = workload. Sortie flags **before** profile; trailing args (incl. `--`) → workload. Built-ins reject unsupported args pre-provision.

```sh
sortie profiles
sortie help profile blender
sortie run --help
sortie run --backend=ssh --host=render-a -d --name shot blender /shared/shot.blend /shared/out 1 24
```

## Profile reference

|Task|Profile|Prepare|Verify|
|-|-|-|-|
|Dev|[shell](shell.md)|TTY or `-d`; no args/env|`sortie ssh ID`|
|Dev|[devcontainer](devcontainer.md)|Dev Container CLI, Docker sock, workspace|`sortie wait ID`, `devcontainer exec` (SSH)|
|Dev|[code-server](code-server.md)|`code-server`, private `PASSWORD`|`:8080`, sign in|
|Dev|[jupyter](jupyter.md)|JupyterLab, non-root, private `JUPYTER_TOKEN`|`:8888`, JupyterLab|
|Dev|[gauntlet](gauntlet.md)|Clean pushed branch, Git ID, GitHub, microagent cfg|`sortie wait ID`, `sortie pull ID`|
|Dev|[paseo](paseo.md)|Linux x86_64, GitHub (latest stable `maci0/paseo-bun`), opt `PASEO_PORT`|Tunnel, `paseo-bun ls`|
|Build|[docker](docker.md)|Root/passwordless sudo; Debian/Ubuntu apt if missing; cloud `--keep`|`sortie wait ID`, `sortie ssh ID 'sudo -n docker info'`|
|Build|[gust](gust.md)|Linux x86-64, Bubblewrap, `gust-` session name|`sortie wait ID`, `gust workers check`|
|Build|[buildkit](buildkit.md)|Docker, worker context|`sortie wait ID`, copy output|
|Build|[playwright](playwright.md)|Playwright CLI, matching browsers+sys deps|`:3000`, logged WS URL|
|Serve|[postgres](postgres.md)|PG tools, non-root, private `POSTGRES_PASSWORD`|`:5432`, `psql`|
|Serve|[redis](redis.md)|`redis-server`|`:6379`, `redis-cli ping`|
|Serve|[ollama](ollama.md)|Ollama, models, accel drivers|`:11434`, `/api/tags`|
|Serve|[vllm](vllm.md)|vLLM, HW, `VLLM_MODEL`|`:8000`, `/v1/models`|
|Job|[ray](ray.md)|Python+Ray, Linux user/net ns, worker script|`sortie wait ID`, output|
|Job|[ghrunner](ghrunner.md)|Trusted private workflows, root/passwordless sudo, `GH_RUNNER_URL`, fresh `GH_RUNNER_TOKEN`|`sortie-ID` in GH Actions|
|Job|[blender](blender.md)|Blender, readable scene, writable out, inclusive frames|Numbered PNGs|
|Job|[Custom script](custom.md)|Local path w/ `/`, shebang, remote interpreter|`sortie wait ID`, `sortie artifacts ls ID`|
|Cluster|[nomad](nomad.md)|Root/passwordless sudo, private RPC to managed/external server|`nomad node status`|
|Cluster|[k0s](k0s.md)|Root/passwordless sudo, `K0S_TOKEN`, controller route, cluster net|`kubectl get nodes`|
|Cluster|[relay](relay.md)|Root/passwordless sudo, public UDP port, workers Sortie reaches over SSH|`scripts/relay-join.sh RELAY WORKER...` prints each address|
|Bench|[bench](bench.md)|Python 3.9+, `curl`, opt `BENCH_SCALE=small`|Final JSON in log|
|Bench|[geekbench](geekbench.md)|Python 3.9+; unlicensed=public|Report & upload policy|

Required binaries must be on `PATH`. Set listed variables in a private `--env-file`. Services bind worker `127.0.0.1`; forward `:` ports over SSH direct-tcpip (`sortie port ID LOCAL:REMOTE`, e.g. `5432:5432`).

![Service profiles listen only on worker 127.0.0.1; sortie port forwards a launcher loopback port over SSH direct-tcpip (e.g. sortie port ID 5432:5432 for postgres).](../assets/diagrams/profiles-services.svg)

## Launch and collect

Preview single-workload SSH [Compose examples](../../examples/README.md): `sortie compose --file PATH config`.

Preflight: `sortie doctor --profile=NAME` + backend opts (cannot check all future VM prereqs). Cloud runs [rendezvous](../rendezvous/README.md) pre-upload.

- **Interactive:** tmux (`Ctrl-b d` detach; `sortie attach ID`).
- **Detached (`-d`):** `--keep` retains cloud VM post-exit; `sortie logs --follow=false --tail 30 ID`; `sortie wait ID` (`shell` has neither).
- **Managed foreground:** waits locally; `--download REMOTE:LOCAL`; `--rm` on success; keep launcher running ([timeouts/cleanup](../fleet/README.md#transfers-and-cleanup)).

Script profiles (all except `shell`, `gauntlet`) default to session dir and are the only profiles accepting `--workdir` and `--image` (privileged Docker, host net, worker Docker required). Keep default workdir for stateful profiles. Pre-restart: check registration tokens, port collisions, repeated side effects.

## Inputs and secrets

`--env-file`: literal `NAME=VALUE` (no shell expansion); repeatable `-e NAME`: launcher env (overrides file). Sent via SSH; keep secrets out of labels/args/logs. See [transfers/artifacts](../fleet/README.md#transfers-and-cleanup), [telemetry](../fleet/README.md#telemetry), [recovery](../recovery.md).
