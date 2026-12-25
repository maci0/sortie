# Detached workload supervision

Use `sortie run -d --supervise PROFILE` to monitor one detached workload on Unix. `--ttl`, `--timeout`, `--publish` and `--restart=on-failure` also opt in. Supervisor plans live with the local session state.

## Detached deadlines and ports

Run a benchmark with a timeout and retain the session for inspection.

```sh
sortie run -d --timeout=30m --name trial bench
sortie supervisor status
sortie health trial
```

- `sortie run -d --ttl 2h ./job.sh`: safe removal on completion or expiry.
- `--timeout 2h`: stops workload on expiry and retains session (with a later `--ttl`, removes at TTL). Monitor retries failed stops/removals for ~2 hours.
- `--publish=LOCAL:REMOTE` (repeatable, e.g. `8080:80`): forwards local loopback while running, reconnecting after SSH drops.

Downloads and `--rm` require foreground runs. Deadlines are absolute; stopped monitors cannot enforce them, and deadlines passing during host sleep apply on wake.

## Restore monitors after a reboot

```sh
sortie supervisor enable
sortie supervisor status
sortie supervisor start
```

`enable` registers the current account and state dir: on Linux, `sortie-supervisor.service` systemd user unit (starts at login; for boot without login, run `loginctl enable-linger "$USER"` per local policy); on macOS, LaunchAgent at next login. `supervisor status` lists running/pending monitors; after reboot or failed stop/removal, inspect and run `supervisor start` to retry pending plans immediately.

The entry pins the absolute executable path and current `PATH` (for `gh` and providers) — disable/re-enable if moving Sortie, changing state dir, or updating `PATH`. Restored monitors do not inherit shell-only exports (`SORTIE_SSH_KEY`, `GH_TOKEN`, provider env) or interactive SSH agents; ensure the startup account can reach workers and use its SSH key. Failed cleanup leaves a pending plan for inspection and manual retry.

`sortie supervisor disable` unregisters startup while keeping running monitors and saved plans.

## Retry a failed workload

```sh
SORTIE_RESTART_RETRIES=5 sortie run -d --restart=on-failure ./job.sh
```

Retries reuse the existing machine (kept for recovery), session, script, and env, appending to the log. Stops retrying on exit 0, 130 (interrupt), 143 (stop), `sortie stop` during wait, Compose replacement, or any started removal (even failed). Lost SSH or missing exit status does not count as workload failure; provisioning/readiness failures use launch rollback. Keep scripts with side effects idempotent.

Retry cap: 1–20 attempts after initial run (default 3); backoff doubles 1s→30s. Attempts persist before restart so interrupts/reboots cannot reset the limit; original TTL/timeout apply throughout. Check `sortie logs ID` and `sortie history ID` after failures.

## Reconnect a tunnel

`sortie port ID LOCAL:REMOTE` and `--publish LOCAL:REMOTE` forward loopback TCP over SSH, reconnecting with 1s→30s exponential backoff (reset after ≥1m uptime). Existing streams drop on disconnect; new connections work once restored. Tunnels cap at 512 concurrent connections, refusing extras with a warning.
