# Managed Nomad jobs and nodes

Start the managed server with `sortie nomad start` and launch workers with the [Nomad profile](../profiles/nomad.md). Commands target that server’s default namespace. When the managed server uses TLS, job and node commands use its saved CA and CLI certificate, including for log streams. If ACLs are enabled, Sortie reads the saved token file and sends the token over verified HTTPS.

A supervisor process stops the server when it is idle or on `sortie nomad stop`. If the supervisor is killed, Linux ends the server with it. On macOS the server keeps running and no longer stops when idle. `sortie nomad stop` still ends it, under the same conditions.

```sh
sortie job run render.nomad.hcl
sortie job ls
sortie job logs -f render
sortie job wait render
sortie job stop render
```

`job run` submits a local HCL jobspec and prints the job and evaluation IDs. Submitting the same job ID again updates that job. Use `job ls` to check scheduling status. `job wait` waits for a batch job's current version and exits successfully when its desired allocations complete. A stopped or failed job, or a job updated while waiting, returns an error.

`job logs` reads stdout from the newest matching allocation for the current job version. Use `--stderr` for stderr, `--task NAME` for a task in a multi-task allocation, and `--alloc UUID` to select a specific allocation belonging to the job. `-f` follows that task until you interrupt it. Nomad keeps the stream open after the task finishes. If Nomad ends it, for example because it lost the worker, the command returns an error. Read logs while the client still retains the allocation. Logs are text; other commands support the global `-o json` option. `job stop` deregisters the job and keeps its history.

```sh
sortie node ls
sortie node stats UUID
sortie node drain UUID
```

Replace `UUID` with the full node ID from `node ls`. Stats include host metrics and the device inventory Nomad knows about. Drain marks the node ineligible for new placements and starts moving allocations without a forced deadline. Check progress before shutting down the worker. To target a worker by Sortie session ID or name, use `sortie drain ID`.

## GPU batch example

On GB10, check [Spark device discovery and the experimental plugin patch](../testing/spark-nomad.md) before submitting a job. A host metadata constraint alone reserves no GPU.

Save the jobspec as `gpu-check.nomad.hcl` and submit it with `sortie job run gpu-check.nomad.hcl`. Use the worker's datacenter if it differs from `dc1`. The target worker needs Docker, the NVIDIA driver and container runtime, and a healthy Nomad NVIDIA device plugin. Check the advertised devices with `sortie node stats UUID`. Nomad leaves the job pending until a worker can satisfy the CPU, memory and GPU requests.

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
