# Sortie documentation

Backend supplies machine; profile runs workload (e.g. [SSH](backend/ssh.md) + [Blender](profiles/blender.md)).

![Select a backend to provision or connect, launch a profile, then inspect the session over SSH.](assets/diagrams/overview.svg)

Colors: blue=launcher, amber=external services/storage, green=remote/workloads; [launch](project/architecture.md#launch)/[removal](recovery.md): blue=steps, amber=decisions, red=refusals/dropped work, green=done.

[Getting started](../README.md#getting-started) · [Usage/prereqs](../README.md#usage) · [CLI ref](cli.md)

## Choose a workflow

| Goal | Start |
|---|---|
| One session | [SSH quickstart](../README.md#try-an-ssh-session) |
| Project | [Compose (`sortie.yaml`/`Sortiefile`)](fleet/README.md#compose) · [Examples](../examples/README.md) |
| Reuse backend | [Defaults/contexts (`config.yaml`)](setup/README.md) |
| Automate | [JSON/schema](../README.md#scripting) · [CLI ref](cli.md) |

## Choose a launch

```sh
sortie run [OPTIONS] PROFILE [ARGS...]
```

1. Pick [backend](backend/README.md) (or [context](setup/README.md)); check `sortie doctor --backend=grok --profile=shell`.
2. Cloud only: pick [rendezvous](rendezvous/README.md) (SSH/provider/RunPod skip).
3. Pick [profile](profiles/README.md) (`sortie profiles` envs, `sortie run --help` flags).
4. [Operate](sessions/README.md) by name/ID; `sortie health ID` checks readiness; keep cloud VMs until outputs collected.

## Backends · where it runs

[Grok](backend/grok.md) · [Antigravity](backend/agy.md) · [SSH](backend/ssh.md) · [Provider](backend/provider.md) · [EC2](backend/ec2.md) · [Tart (macOS)](backend/tart.md) · [RunPod](backend/runpod.md)

## Profiles · what it runs

[Profile reference](profiles/README.md#profile-reference) (workloads, prereqs, examples).

## Operate and troubleshoot

| Task | Guides |
|---|---|
| Configure | [Contexts/defaults](setup/README.md) · [Validate/view](setup/README.md#local-configuration-commands) · [Completion](setup/completion.md) · [Doctor/cache](setup/diagnostics.md) |
| Sessions | [Inspect](sessions/README.md) · [Supervision](sessions/supervision.md) · [Archives](sessions/archive.md) · [Local state](sessions/local-state.md) · [Recovery](recovery.md) |
| Troubleshoot | [SSH](setup/troubleshooting.md) · [Diagnose](sessions/diagnose.md) · [Journal](sessions/journal.md) · [Audit log](sessions/audit.md) |
| Monitor/copy | [Stats](sessions/stats.md) · [Timeline](sessions/README.md#timeline) · [libvirt](sessions/libvirt.md) · [Copy](sessions/copy.md) |
| Services | [Watch](fleet/watch.md) · [Rolling](fleet/rolling.md) · [Locks](fleet/locks.md) · [Budget](fleet/budget.md) |
| Fleets | [Compose/telemetry](fleet/README.md) · [Envs](fleet/environments.md) · [Sync/cache](fleet/sync.md) · [Reconcile](fleet/reconcile.md) · [Examples](../examples/README.md) |
| Nomad | [Jobs/nodes](nomad/README.md) · [TLS/ACLs](nomad/security.md) |
| Verify | [E2E](testing/README.md) · [Nomad](testing/nomad.md) · [Live](labs/live-verification.md) |
| Design | [Architecture](project/architecture.md) · [Threat model](project/THREAT_MODEL.md) · [Security](../SECURITY.md) · [Site](project/site.md) |

## Detached deadlines and ports

[Supervision](sessions/supervision.md#detached-deadlines-and-ports) (timed benchmark, monitor recovery).

## Measurements and deployment notes

- [VM limits/benchmarks](labs/vm-benchmarks.md) · [k0s/Tailscale](labs/grok-tailscale-kubernetes.md) · [Grok CNI](labs/grok-cni-performance.md) · [Grok relay/userspace](labs/grok-relay-and-userspace.md) · [Agy k8s](labs/antigravity-kubernetes.md)
- [Grok dashboard API](labs/grok-dashboard-api.md) (CLI-reachable routes) · [Sidebar/machine API](labs/grok-sidebar-api.md) (status/files sans SSH) · [Protobuf API](labs/grok-protobuf-api.md) ([`.proto`](labs/grok-protobuf/README.md))
- [Launch determinism](labs/grok-launch-determinism.md) · [Hold prompts](labs/grok-hold-prompt.md) · [Token/cache use](labs/grok-token-usage.md)
- [virt-manager latency](labs/virt-manager-latency.md) · [Rendezvous/profile E2E](labs/address-discovery-and-profile-e2e.md) · [User-Mode XNU & Darling](labs/user-mode-xnu.md)

## Project records

[Roadmap](../roadmap.md) · [Ideas](project/IDEAS.md) · [Provenance](provenance.md)
