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

Preview is the default and uses local records. `--yes` applies the plan, and `--dry-run` forces preview. Use `--template NAME` to select a saved manifest instead of `--file`. Options may come before or after the service name.

Sortie locks the project during apply and handles one replica at a time. Every desired slot must have an unambiguous script session. The service's replica count must fit within `max_per_pass` and the project must have room for one extra session under `max_sessions`, including retained sessions. Sortie launches each replacement from the current manifest and waits for its healthcheck before ordinary removal of the predecessor. Removal checks declared download receipts and uses the same safeguards as Compose scale-down. Each launch, including its readiness check, has the ordinary startup limit.

An error stops the update at that slot. Earlier replacements remain in place. Failed launches use the ordinary launch cleanup. If an interruption leaves both session records or removal fails, inspect them with `compose ps`. Confirm the replacement is ready before removing the predecessor and use `compose wait` to collect any required downloads. Resolve the retained pair before another rollout. Each invocation plans against the current sessions, including replicas replaced by an earlier invocation.
