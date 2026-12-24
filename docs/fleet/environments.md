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

1. Check the plan with `sortie compose config`. Use new upload destinations. Pin an image by digest in `image`. The service's `lock` mapping checks local files only: each key is a file path and each value its lowercase SHA-256 digest (for `./scripts/bootstrap.sh`, the digest from `sha256sum scripts/bootstrap.sh`). A mismatch aborts the plan. Only commands that launch read these files, setup scripts and profile locks, so `ps`, `logs`, `wait`, `restart` and `down` still work after they change.
2. Run `sortie compose up -d`. Sortie uploads inputs, restores available [build caches](sync.md) and pipes each setup file to Bash over SSH in order, in the login directory, before the profile starts. Scripts run with an empty standard input. A script cut off by a lost connection does not run. `sortie run --setup=FILE` does the same for one launch; repeat the flag for more files. A failed script ends the launch and shows its output. Setup does not source the profile environment. Setup and health checks run on the host even for container profiles. Use trusted manifests and keep credentials in private env files.
3. The optional readiness command runs in the requested workdir and retries until success or timeout (defaults: two seconds between checks, one minute total). Sortie redials a lost connection within that total. Failure triggers launch rollback; on persistent machines, changes outside the session directory can survive it.
4. Save reusable outputs with `sortie cache-save worker` or [archive artifacts](../sessions/archive.md) before removal. A `ttl` also removes the session as soon as its workload ends: leave it out for a service whose results stay on the machine. Use `sortie compose --dry-run down` to preview cleanup.

For Gauntlet, `versions` maps `gauntlet` and `microagent` to exact release tags; omitted entries use the latest release. Sortie checks the returned tag and verifies release checksums. The Paseo profile always resolves the latest stable fork release. `sortie -o json snapshot ID` shows recorded tool versions, profile, backend and base revision, not launch arguments, environment variables, addresses or file contents.

`connect_attempts` sets the initial SSH attempt count (1–20, default 5); dial retries reuse the same machine. Workload retries require a detached script on Unix and reuse its machine and uploaded environment. TTL starts with provisioning and cannot be combined with declared downloads. Compose `timeout` still limits the wait phase. See [supervision](../sessions/supervision.md).
