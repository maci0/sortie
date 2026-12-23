# Detached workload supervision

Use `sortie run -d --supervise PROFILE` to monitor one detached workload on Unix. `--ttl`, `--timeout`, `--publish` and `--restart=on-failure` also opt in. Supervisor plans live with the local session state.

## Detached deadlines and ports

Run a benchmark with a timeout and retain the session for inspection.

```sh
sortie run -d --timeout=30m --name trial bench
sortie supervisor status
sortie health trial
```

- `sortie run -d --ttl 2h ./job.sh` requests safe removal on completion or expiry.
- `--timeout 2h` requests a workload stop on expiry and retains the session for recovery. With a later `--ttl`, the session is kept until then and removed. The monitor retries a failed stop or removal for about two hours.
- `--publish=LOCAL:REMOTE` (for example, `--publish 8080:80`) forwards a local loopback port while the monitor runs and retries after SSH disconnects. Repeat it for more ports.

Downloads and `--rm` require a foreground run. Deadlines are absolute. Keep the launcher awake and connected because stopped monitors cannot enforce deadlines. A deadline that passes while the launcher sleeps applies when it wakes.

## Restore monitors after a reboot

```sh
sortie supervisor enable
sortie supervisor status
sortie supervisor start
```

`enable` configures the current account and Sortie state directory. On Linux, it enables the `sortie-supervisor.service` systemd user unit. The user manager starts at login. To start it at boot without a login, separately enable lingering with `loginctl enable-linger "$USER"`, subject to local policy. On macOS, the LaunchAgent runs at the next login. `sortie supervisor status` lists running and pending monitors. After reboot or a failed stop or removal, inspect the session and run `sortie supervisor start` to retry pending plans immediately.

The startup entry references the current executable by absolute path. Keep Sortie at that path, or disable and enable startup again when moving it or changing the state directory. The entry also records the current `PATH`, where a restored monitor finds `gh` and provider executables. Run `enable` again when it changes. A restored monitor sees no other variable that only your shell exports, such as `SORTIE_SSH_KEY`, `GH_TOKEN` or a provider setting. Ensure the startup account can reach the worker and use its SSH key. An SSH agent from an interactive login may be unavailable. Failed cleanup leaves a pending plan for inspection and manual retry.

`sortie supervisor disable` removes startup registration. Running monitors and saved plans remain available.

## Retry a failed workload

```sh
SORTIE_RESTART_RETRIES=5 sortie run -d --restart=on-failure ./job.sh
```

A script retry reuses the existing machine (kept available for recovery), session, uploaded script and environment, and appends to its log. A zero exit status, interrupt status 130 or stop status 143 ends retries. So does `sortie stop` during the wait for a retry, a Compose replacement of the session or a removal that has begun, even one that failed. A lost SSH connection or missing exit status cannot establish workload failure. Failures during provisioning or readiness follow the launch rollback path. Use an idempotent script when it has external side effects.

The retry limit is 1–20 attempts after the initial run (default 3). The supervisor doubles the wait from 1 second up to 30 seconds. It records each attempt before requesting a restart so interruption or reboot cannot reset the limit. The original TTL and timeout still apply while waiting and across retries. Review `sortie logs ID` and `sortie history ID` after failures.

## Reconnect a tunnel

`sortie port ID LOCAL:REMOTE` and `--publish LOCAL:REMOTE` forward a loopback TCP port through SSH. After a disconnect, Sortie reconnects with exponential backoff from 1 to 30 seconds. A connection that stays up for at least a minute resets the backoff. Existing TCP streams end when the SSH connection drops. Clients can open new connections once the tunnel returns. A tunnel carries up to 512 connections at a time and refuses more with a warning.
