# Choose a profile

The [backend](../backend/README.md) supplies a machine. The profile determines what starts there. Put Sortie options **before** the profile. Every later argument reaches the workload, including a literal `--`. Sortie refuses arguments that a built-in profile does not take before starting a machine.

```sh
sortie profiles
sortie help profile blender
sortie run --help
sortie run --backend=ssh --host=render-a -d --name shot blender /shared/shot.blend /shared/out 1 24
```

## Profile reference

| Task | Profile | What to prepare | Check the result |
| --- | --- | --- | --- |
| Review or develop | [shell](shell.md) | Interactive terminal or `-d`. Takes no arguments or env file | `sortie ssh ID` |
| Review or develop | [devcontainer](devcontainer.md) | Dev Container CLI, Docker socket access and a configured workspace on the worker | `sortie wait ID`, then `devcontainer exec` over SSH |
| Review or develop | [code-server](code-server.md) | code-server on PATH and `PASSWORD` in a private env file | Forward port 8080 over SSH and sign in |
| Review or develop | [jupyter](jupyter.md) | JupyterLab on PATH, an unprivileged user and `JUPYTER_TOKEN` in a private env file | Forward port 8888 over SSH and open JupyterLab |
| Review or develop | [gauntlet](gauntlet.md) | Clean pushed branch, Git identity, GitHub access and microagent config | `sortie wait ID`, then `sortie pull ID` |
| Review or develop | [paseo](paseo.md) | Linux x86_64 with GitHub access. Latest stable maci0/paseo-bun, optional `PASEO_PORT` | Forward the daemon port and run `paseo-bun ls` against the tunnel |
| Build and test | [docker](docker.md) | Root or passwordless sudo. Debian/Ubuntu package access if Docker is missing. Use `--keep` on cloud VMs | `sortie wait ID`, then `sortie ssh ID 'sudo -n docker info'` |
| Build and test | [buildkit](buildkit.md) | Docker access and a build context on the worker | `sortie wait ID`, then copy the build output |
| Build and test | [playwright](playwright.md) | Playwright CLI, matching browser binaries and system dependencies | Forward port 3000 over SSH and connect to the WebSocket URL from the log |
| Serve data or models | [postgres](postgres.md) | PostgreSQL tools, an unprivileged user and `POSTGRES_PASSWORD` in a private env file | Forward port 5432 over SSH and connect with `psql` |
| Serve data or models | [redis](redis.md) | `redis-server` on PATH | Forward port 6379 over SSH and run `redis-cli ping` |
| Serve data or models | [ollama](ollama.md) | Ollama on PATH, models and any required accelerator drivers | Forward port 11434 over SSH and request `/api/tags` |
| Serve data or models | [vllm](vllm.md) | vLLM on PATH, compatible hardware and `VLLM_MODEL` in an env file | Forward port 8000 over SSH and request `/v1/models` |
| Run a job | [ray](ray.md) | Python with Ray, Linux user and network namespaces, and a script on the worker | `sortie wait ID`, then inspect the job's output |
| Run a job | [ghrunner](ghrunner.md) | Trusted private workflows, root or passwordless sudo, `GH_RUNNER_URL` and fresh `GH_RUNNER_TOKEN` | Check runner `sortie-ID` in GitHub Actions |
| Run a job | [blender](blender.md) | Blender on PATH, readable scene, writable output directory and inclusive frame range | Verify the numbered PNGs |
| Run a job | [Custom script](custom.md) | Local path containing `/`, shebang and matching remote interpreter | `sortie wait ID` and `sortie artifacts ls ID` |
| Join a cluster | [nomad](nomad.md) | Root or passwordless sudo and private RPC to a managed or external server | `nomad node status` against the server |
| Join a cluster | [k0s](k0s.md) | Root or passwordless sudo, `K0S_TOKEN`, controller route and cluster networking | `kubectl get nodes` |
| Measure a machine | [bench](bench.md) | Python 3.9+ and curl. Optional `BENCH_SCALE=small` | Read the final JSON report in the log |
| Measure a machine | [geekbench](geekbench.md) | Python 3.9+. Unlicensed results are public | Check the report and upload policy |

![Service profiles listen only on the worker's 127.0.0.1. sortie port forwards a launcher loopback port to it through SSH direct-tcpip, for example sortie port ID 5432:5432 for postgres.](../assets/diagrams/profiles-services.svg)

## Launch and collect

Preview single-workload SSH [Compose examples](../../examples/README.md) with `sortie compose --file PATH config`.

Run `sortie doctor --profile=NAME` with matching backend options (preflight cannot check every future VM prerequisite). Cloud launches perform [rendezvous](../rendezvous/README.md) before uploading profiles.

- **Interactive:** attaches to tmux (`Ctrl-b d` detaches; `sortie attach ID` returns).
- **Detached (`-d`):** add `--keep` to keep a cloud VM after exit. `sortie logs --follow=false --tail 30 ID` snapshots output; `sortie wait ID` returns exit status (`shell` has neither).
- **Managed foreground:** waits locally (`--download REMOTE:LOCAL` collects, `--rm` cleans up safely on success; keep launcher running — see [timeouts and cleanup](../fleet/README.md#transfers-and-cleanup)).

Script profiles default to the session dir and are the only profiles accepting `--workdir` and `--image` (runs Docker privileged with host networking; requires Docker on the worker). Keep the default workdir for stateful profiles. Before restarting a script, consider registration tokens, port collisions, and repeated side effects.

## Inputs and secrets

`--env-file` parses literal `NAME=VALUE` lines without shell expansion; repeatable `-e NAME` copies launcher env vars (overriding file entries). All travel over SSH; keep secrets out of labels, args, and logs. See [transfers and artifacts](../fleet/README.md#transfers-and-cleanup), [telemetry](../fleet/README.md#telemetry), and [recovery](../recovery.md).
