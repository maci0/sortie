# Compose rolling updates

Opt-in for long-running script services: quoted label `rolling: "true"` + `healthcheck` verifying replacement readiness. Requires ≥1 active replica, no `ttl`, no idle scaling. Old/new overlap; isolate ports, writable paths, resources (especially shared SSH hosts).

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

Preview is default (local records; `--dry-run` forces); `--yes` applies. Use `--template NAME` instead of `--file`. Options before/after service name.

Apply locks project, updates 1 replica at a time. Every desired slot MUST have unambiguous script session; replicas MUST fit `max_per_pass`; `max_sessions` MUST allow +1 session (incl. retained). Each replacement launches from current manifest (ordinary startup limit), MUST pass healthcheck before ordinary removal of predecessor (same download-receipt/safety checks as scale-down).

Errors stop rollout at that slot (prior replacements stay; failed launches roll back). Interrupted pair or removal failure: inspect `compose ps`, verify replacement readiness, collect downloads via `compose wait`, resolve pair before next rollout. Each run plans against current sessions (incl. prior replacements).
