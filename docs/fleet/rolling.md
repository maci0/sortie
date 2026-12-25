# Compose rolling updates

Opt a long-running script service into rolling updates with the quoted label `rolling: "true"` and a healthcheck that confirms readiness of the replacement itself. The service needs at least one active replica and no TTL or idle scaling. Old and new workloads overlap, so isolate ports, writable paths and other resources as needed, especially for SSH services on a shared host.

```yaml
services:
  worker:
    backend: provider
    provider: your-provider
    profile: ./worker.sh
    profile_name: queue-worker
    replicas: 2
    labels:
      rolling: "true"
    healthcheck:
      command: ./check-worker-ready.sh
      interval: 2s
      timeout: 1m
provisioning:
  max_per_pass: 2
  max_sessions: 3
```

```sh
sortie compose rolling-update --file sortie.yaml worker
sortie compose rolling-update --file sortie.yaml --yes worker
```

Preview is default (reads local records; `--dry-run` forces preview); `--yes` applies. Use `--template NAME` instead of `--file`. Options go before or after the service name.

Apply locks the project and updates one replica at a time. Every desired slot must have an unambiguous script session; replicas must fit `max_per_pass`, and `max_sessions` must allow one extra session (including retained ones). Each replacement launches from the current manifest (ordinary startup limit) and must pass its healthcheck before ordinary removal of its predecessor (same download-receipt and safety checks as scale-down).

Errors stop the rollout at that slot (earlier replacements remain; failed launches roll back normally). If interruption leaves both records or removal fails, inspect with `compose ps`, verify replacement readiness, collect required downloads via `compose wait`, and resolve the pair before another rollout. Each run plans against current sessions, including prior replacements.
