# Managed Nomad jobs and nodes

Start server: `sortie nomad start`; launch workers: [Nomad profile](../profiles/nomad.md). Targets default namespace; reuses saved CA/CLI cert under TLS (incl. log streams); sends saved ACL token over verified HTTPS.

Supervisor stops server on idle or `sortie nomad stop`. Killing supervisor stops server on Linux; on macOS server stays up without idle shutdown (`sortie nomad stop` still works under same conditions).

```sh
sortie job run render.nomad.hcl
sortie job ls
sortie job logs -f render
sortie job wait render
sortie job stop render
```

- `job run`: submits local HCL jobspec (updates existing job ID), prints job/eval IDs. `job ls`: status. `job wait`: succeeds when desired allocs for current batch version finish; stopped/failed/concurrently updated error.
- `job logs`: stdout of newest matching alloc for current version (`--stderr`, `--task NAME`, `--alloc UUID`). `-f` follows until interrupted (Nomad keeps streams open post-exit; server-closed e.g. lost worker errors). Read while client retains alloc. Text-only; other commands support global `-o json`. `job stop`: deregisters job, keeps history.

```sh
sortie node ls
sortie node stats UUID
sortie node drain UUID
```

Full `UUID` from `node ls`. `node stats`: host metrics + Nomad device inventory (TTY summary; full JSON when redirected or `-o json`). `node drain`: marks ineligible, migrates allocs without forced deadline (verify pre-shutdown); by Sortie session ID/name: `sortie drain ID`.

## GPU batch example

GB10: see [Spark device discovery and experimental plugin patch](../testing/spark-nomad.md) first (host metadata constraints alone reserve no GPU).

Save `gpu-check.nomad.hcl`, run `sortie job run gpu-check.nomad.hcl` (adjust `datacenters` if not `dc1`). Needs Docker, NVIDIA driver + container runtime, healthy Nomad NVIDIA device plugin (`sortie node stats UUID`); jobs stay pending until CPU/mem/GPU match.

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

Output: `sortie job logs gpu-check`; completion: `sortie job wait gpu-check`.

[Documentation](../README.md) · [Secure managed Nomad](security.md)
