# Reproducible workers

Use Compose for identical files, setup and readiness checks across workers. Run commands from the project directory. Local paths resolve against the launcher's current directory, even with a saved template.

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

1. Preview with `sortie compose config`. Use new upload destinations and digest-pinned `image` refs. `lock` checks local files only (`path: lowercase-sha256`, e.g. from `sha256sum scripts/bootstrap.sh`); mismatches abort. Only launch commands read locked files, setup scripts, and profile locks, so `ps`, `logs`, `wait`, `restart`, and `down` still work after they change.
2. Run `sortie compose up -d`. Sortie uploads inputs, restores [build caches](sync.md), and pipes each setup script to Bash over SSH in order from the login dir before profile startup (empty stdin; cut-off scripts do not run; failure aborts launch with output). `sortie run --setup=FILE` (repeatable) does the same for single launches. Setup does not source the profile env; setup and healthchecks run on the host even for container profiles. Use trusted manifests and private env files for credentials.
3. Optional readiness checks run in `workdir` until success or timeout (defaults: 2s interval, 1m timeout), redialing lost connections within the timeout. Failure rolls back launch (changes outside the session dir may survive on persistent hosts).
4. Save outputs with `sortie cache-save worker` or [archive artifacts](../sessions/archive.md) before removal. `ttl` removes the session when its workload exits (omit if outputs stay on the machine). Preview cleanup with `sortie compose --dry-run down`.

For Gauntlet, `versions` pins exact `gauntlet`/`microagent` release tags (omitted entries use latest), verifying tags and checksums; Paseo always resolves the latest stable fork release. `sortie -o json snapshot ID` shows recorded tool versions, profile, backend, and base revision (no args, env vars, addresses, or file contents).

`connect_attempts` sets initial SSH attempts (1–20, default 5) on the same machine. Workload restarts require a detached Unix script and reuse its machine and env. `ttl` starts at provisioning and cannot combine with declared downloads. Compose `timeout` bounds only the wait phase. See [supervision](../sessions/supervision.md).
