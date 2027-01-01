# Detached workload supervision

`sortie run -d --supervise PROFILE` monitors 1 detached workload on Unix (`--ttl`, `--timeout`, `--publish`, `--restart=on-failure` also opt in). Plans stored in local session state.

## Detached deadlines and ports

Benchmark w/ timeout, keeping session to inspect:

```sh
sortie run -d --timeout=30m --name trial bench
sortie supervisor status
sortie health trial
```

- `sortie run -d --ttl 2h ./job.sh`: safe `rm` on completion or expiry.
- `--timeout 2h`: stops workload on expiry, keeps session (later `--ttl` removes at TTL). Monitor retries failed stops/removals ~2h.
- `--publish=LOCAL:REMOTE` (repeatable, e.g. `8080:80`): loopback forward while running; reconnects on SSH drop.

Downloads & `--rm` require foreground. Deadlines absolute; stopped monitors cannot enforce; deadlines passed during host sleep apply on wake.

## Restore monitors after a reboot

```sh
sortie supervisor enable
sortie supervisor status
sortie supervisor start
```

- `enable`: registers current account + state dir: Linux `sortie-supervisor.service` systemd user unit (login start; boot sans login needs `loginctl enable-linger "$USER"` per policy); macOS LaunchAgent at next login.
- `status`: lists running/pending monitors; post-reboot or failed stop/rm, inspect + `supervisor start` to retry pending plans immediately.
- Pins abs exe path + current `PATH` (`gh`/providers); disable/re-enable if moving Sortie, changing state dir, or updating `PATH`. Restored monitors lack shell-only exports (`SORTIE_SSH_KEY`, `GH_TOKEN`, provider env) & interactive SSH agents; startup account must reach workers w/ its SSH key. Failed cleanup leaves pending plan for inspection/manual retry.
- `sortie supervisor disable`: unregisters startup; keeps running monitors + saved plans.

Monitors do not keep Grok VMs awake: see [Keepalive service](../backend/grok.md#keepalive-service).

## Retry a failed workload

```sh
SORTIE_RESTART_RETRIES=5 sortie run -d --restart=on-failure ./job.sh
```

- Reuses machine (kept for recovery), session, script, env; appends log. Keep side-effecting scripts idempotent.
- Stops retrying on exit 0, 130 (SIGINT), 143 (SIGTERM), `sortie stop` during wait, Compose replace, or any started `rm` (even failed). Lost SSH / missing exit ≠ workload failure; provisioning/readiness failures use launch rollback.
- Cap: 1–20 retries post-initial (default 3); backoff doubles 1s→30s. Count persisted pre-restart (survives interrupts/reboots); original TTL/timeout apply. Check `sortie logs ID` / `sortie history ID`.

## Reconnect a tunnel

`sortie port ID LOCAL:REMOTE` & `--publish LOCAL:REMOTE`: loopback TCP over SSH; reconnects 1s→30s exp backoff (resets after ≥1m uptime). Existing streams drop on disconnect; new conns work post-restore. Cap: 512 concurrent conns (extras refused w/ warning).
