# Reproducible workers

Compose applies identical files, setup, readiness across workers. Run from project dir; local paths resolve from launcher cwd (even for saved templates).

```yaml
services:
  worker:
    backend: ssh
    host: builder
    profile: ./scripts/worker.sh
    profile_name: queue-worker
    workdir: /srv/build
    upload:
      - ./src:/srv/build/src
    cache:
      - ~/.cache/go-build
    setup:
      - ./scripts/bootstrap.sh
    healthcheck:
      command: test -f ready
      interval: 2s
      timeout: 1m
    connect_attempts: 5
    restart: on-failure
    ttl: 4h
```

1. Preview: `sortie compose config`. Use new upload dests, digest-pinned `image`. `lock` verifies local files only (`path: lowercase-sha256`, e.g. `sha256sum scripts/bootstrap.sh`); mismatches abort. Only launch commands read `lock`/`setup`/`profile_lock`; `ps`/`logs`/`wait`/`restart`/`down` still work after edits.
2. Launch: `sortie compose up -d` uploads inputs, restores [build caches](sync.md), pipes each `setup` script to Bash over SSH in order from login dir pre-profile (empty stdin; cut-off scripts don't run; failure aborts with output). Single launch: `sortie run --setup=FILE` (repeatable). Setup does NOT source profile env; setup + healthchecks run on host even for container profiles. Use trusted manifests + private env files for credentials.
3. Readiness (`healthcheck`): runs in `workdir` until pass/timeout (defaults: `2s` interval, `1m` timeout), redialing lost connections within timeout. Failure rolls back launch (changes outside session dir may survive on persistent hosts).
4. Save outputs (`sortie cache-save worker` or [archive artifacts](../sessions/archive.md)) pre-removal. `ttl` removes session on workload exit (omit to keep outputs). Preview: `sortie compose --dry-run down`.

Gauntlet `versions`: pins exact `gauntlet`/`microagent` release tags (omitted = latest), verifies tags + checksums. Paseo always resolves latest stable fork release. `sortie -o json snapshot ID`: tool versions, profile, backend, base revision (no args, env vars, addresses, file contents).

`connect_attempts`: initial SSH attempts (1–20, default 5) on same machine. Workload restarts need detached Unix script, reuse machine/env. `ttl` starts at provisioning, incompatible with declared downloads. Compose `timeout` bounds wait phase only. See [supervision](../sessions/supervision.md).
