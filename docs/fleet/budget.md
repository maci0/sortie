# Machine-hour budget

`sortie budget` reports time reserved by Sortie-managed machines since midnight UTC, including active reservations, and counts overlapping reservations separately. Grok, Antigravity and external provider launches count; SSH sessions use an existing machine and are excluded.

```sh
sortie budget
sortie -o json budget
sortie budget --daily-hours 24 --max-active 4
sortie budget --daily-hours 0 --max-active 0
```

Both limits start disabled; zero disables one. A set limit persists in the local session store and applies to subsequent launches, including parallel fleet launches. Updating one limit leaves the other in effect.

- `--daily-hours` blocks new reservations once the elapsed total reaches the threshold; running machines can continue past it. At midnight UTC the total resets and active reservations accrue to the new day.
- `--max-active` blocks new reservations when that many are open, including launches still provisioning.

A reservation starts immediately before provisioning and ends when Sortie records successful release or confirms terminal state during prune. The report measures reservation time, including provisioning and cleanup, by the local clock. The ledger excludes provider billing, VM uptime, and machines launched before budgeting was installed or from another session store.

If a machine stops outside Sortie, use `sortie rm ID` or, for eligible sessions, `sortie prune --yes` so Sortie can verify cleanup and close its reservation. Failed cleanup leaves the reservation active for retry. If provisioning was interrupted before Sortie recorded a resource handle, inspect the backend and the operation journal before resolving the session.
