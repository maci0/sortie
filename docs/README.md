# Sortie documentation

A backend supplies the machine. A profile runs the workload. Pair the [SSH backend](backend/ssh.md) with the [Blender profile](profiles/blender.md) to render on existing workers.

![Select a backend to provision or connect, launch a profile, then inspect the session over SSH.](assets/diagrams/overview.svg)

Blue marks the launcher, amber external services and storage, green the remote machine and workloads. In the [launch](project/architecture.md#launch) and [removal](recovery.md) flowcharts, blue marks steps, amber decisions, red refusals and dropped work, and green completion.

[Getting started](../README.md#getting-started) · [CLI usage and prerequisites](../README.md#usage) · [CLI reference](cli.md)

## Choose a workflow

| Goal | Start here |
| --- | --- |
| Try one session | [Check an SSH host, run a command and clean up](../README.md#try-an-ssh-session) |
| Define a project | [Compose with `sortie.yaml` or a custom `Sortiefile`](fleet/README.md#compose) · [Example manifests](../examples/README.md) |
| Reuse a backend across projects | [Launcher defaults and contexts in `config.yaml`](setup/README.md) |
| Automate runs | [JSON output and schema](../README.md#scripting) · [Command reference](cli.md) |

## Choose a launch

```sh
sortie run [OPTIONS] PROFILE [ARGS...]
```

1. [Choose a backend](backend/README.md), optionally save it in a [context](setup/README.md), and check the launcher with `sortie doctor --backend=grok --profile=shell`.
2. For a cloud agent, [choose a rendezvous](rendezvous/README.md) to discover the SSH endpoint. Direct SSH, provider, and RunPod launches skip this step.
3. [Choose a profile](profiles/README.md). Use `sortie profiles` for environment keys and `sortie run --help` for options.
4. [Operate the session](sessions/README.md) by name or ID. Run `sortie health ID` to check workload readiness. Keep cloud machines until you have collected the outputs.

## Backends · where it runs

[Grok](backend/grok.md) · [Antigravity](backend/agy.md) · [SSH](backend/ssh.md) · [External provider](backend/provider.md) · [RunPod](backend/runpod.md)

## Profiles · what it runs

See the [profile reference](profiles/README.md#profile-reference) for all workloads, prerequisites and launch examples.

## Operate and troubleshoot

| Task | Guides |
| --- | --- |
| Configure the launcher | [Backend contexts and launch defaults](setup/README.md) · [Validate and view configuration](setup/README.md#local-configuration-commands) · [Shell completion](setup/completion.md) · [Doctor and release cache](setup/diagnostics.md) |
| Manage sessions | [Inspection](sessions/README.md) · [Supervision](sessions/supervision.md) · [Archives](sessions/archive.md) · [Local state](sessions/local-state.md) · [Recovery and failure handling](recovery.md) |
| Troubleshoot | [SSH walkthrough](setup/troubleshooting.md) · [Support bundles](sessions/diagnose.md) · [Operation journal](sessions/journal.md) |
| Monitor and transfer | [Resource dashboard](sessions/stats.md) · [virt-manager and screenshots](sessions/libvirt.md) · [Resumable copies](sessions/copy.md) |
| Deploy services | [Init and watch](fleet/watch.md) · [Rolling updates](fleet/rolling.md) · [Profile locks](fleet/locks.md) · [Budgets](fleet/budget.md) |
| Run fleets | [Compose, transfers and telemetry](fleet/README.md) · [Reproducible environments](fleet/environments.md) · [Sync and build caches](fleet/sync.md) · [Automatic replacement for opted-in workers](fleet/reconcile.md) · [Single-profile Compose examples](../examples/README.md) |
| Manage Nomad | [Jobs and nodes](nomad/README.md) · [TLS and ACLs](nomad/security.md) |
| Verify deployments | [End-to-end testing](testing/README.md) · [Nomad integration test](testing/nomad.md) · [Live verification](labs/live-verification.md) |
| Understand the design | [Architecture and provider protocol](project/architecture.md) · [Threat model](project/THREAT_MODEL.md) · [Security reporting](../SECURITY.md) · [Project page](project/site.md) |

## Detached deadlines and ports

See [supervision](sessions/supervision.md#detached-deadlines-and-ports) for a timed benchmark and monitor recovery.

## Measurements and deployment notes

- [VM limits and benchmarks](labs/vm-benchmarks.md)
- [k0s over Tailscale on Grok](labs/grok-tailscale-kubernetes.md)
- [Grok CNI performance](labs/grok-cni-performance.md)
- [Grok relay and userspace networking](labs/grok-relay-and-userspace.md)
- [Antigravity Kubernetes trial](labs/antigravity-kubernetes.md)
- [Grok dashboard API](labs/grok-dashboard-api.md): dashboard routes and which the grok CLI login reaches
- [Grok sidebar and machine API](labs/grok-sidebar-api.md): live agent status and VM files without SSH
- [Protobuf definitions in the Grok CLI](labs/grok-protobuf-api.md): all services and messages, and how they were extracted ([`.proto` files](labs/grok-protobuf/README.md))
- [What a Grok launch leaves to the agent](labs/grok-launch-determinism.md)
- [Launch prompts for Grok agents](labs/grok-hold-prompt.md)
- [Token and cache use of Grok agents](labs/grok-token-usage.md)
- [Latency of virt-manager on distant machines](labs/virt-manager-latency.md)
- [Address discovery without ntfy, and profile end-to-end runs](labs/address-discovery-and-profile-e2e.md)

## Project records

[Roadmap](../roadmap.md) · [Deferred ideas](project/IDEAS.md) · [Evidence and provenance](provenance.md)
