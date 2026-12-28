# Managed Nomad jobs and nodes

Start the managed server with `sortie nomad start` and launch workers via the [Nomad profile](../profiles/nomad.md). Commands target the server's default namespace, reusing its saved CA/CLI cert when TLS is enabled (including log streams) and sending the saved ACL token over verified HTTPS.

A supervisor stops the server when idle or on `sortie nomad stop`. Killing the supervisor stops the server on Linux; on macOS the server stays up without idle shutdown, though `sortie nomad stop` still works under the same conditions.

```sh
sortie job run render.nomad.hcl
sortie job ls
sortie job logs -f render
sortie job wait render
sortie job stop render
```

`job run` submits a local HCL jobspec (updating existing job IDs) and prints job/evaluation IDs. `job ls` shows status. `job wait` succeeds when desired allocations for the current batch version finish; stopped, failed, or concurrently updated jobs error.

`job logs` reads stdout of the newest matching allocation for the current version (`--stderr`, `--task NAME`, `--alloc UUID`). `-f` follows until interrupted (Nomad keeps streams open after task exit; server-closed streams, e.g. lost worker, error). Read logs while the client retains the allocation. Logs are text; other commands support global `-o json`. `job stop` deregisters the job, keeping history.

```sh
sortie node ls
sortie node stats UUID
sortie node drain UUID
```

Use the full node `UUID` from `node ls`. `node stats` shows host metrics and Nomad's device inventory: a summary on a terminal, all of it as JSON when redirected or with `-o json`. `node drain` marks ineligible and migrates allocations without a forced deadline (verify before shutdown); target by Sortie session ID/name with `sortie drain ID`.

## GPU batch example

On GB10, see [Spark device discovery and the experimental plugin patch](../testing/spark-nomad.md) first (host metadata constraints alone reserve no GPU).

Save as `gpu-check.nomad.hcl` and run `sortie job run gpu-check.nomad.hcl` (adjust `datacenters` if not `dc1`). Requires Docker, NVIDIA driver + container runtime, and a healthy Nomad NVIDIA device plugin (check via `sortie node stats UUID`); Nomad leaves jobs pending until CPU, memory, and GPU match.

```hcl
job "gpu-check" {
  datacenters = ["dc1"]
  type        = "batch"

  group "gpu" {
    task "check" {
      driver = "docker"

      config {
        image   = "nvidia/cuda:12.4.1-base-ubuntu22.04"
        command = "nvidia-smi"
      }

      resources {
        cpu    = 500
        memory = 1024

        device "nvidia/gpu" {
          count = 1
        }
      }
    }
  }
}
```

Read the output with `sortie job logs gpu-check` and confirm completion with `sortie job wait gpu-check`.

[Documentation](../README.md) · [Secure managed Nomad](security.md)
