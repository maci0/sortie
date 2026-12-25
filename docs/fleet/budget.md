# Machine-hour budget

`sortie budget` reports Sortie-managed machine reservation time since midnight UTC (active included, overlapping counted separately). Grok, Antigravity, and external providers count; SSH uses existing hosts and is excluded.

```sh
sortie budget
sortie -o json budget
sortie budget --daily-hours 24 --max-active 4
sortie budget --daily-hours 0 --max-active 0
```

Both limits start disabled (0 disables one), persist in the local session store, and apply to future launches (including parallel fleet launches). Updating one keeps the other.

- `--daily-hours` blocks new reservations once elapsed time reaches the cap (running machines continue). Resets at midnight UTC, with active reservations accruing to the new day.
- `--max-active` blocks new reservations at that open count, including still-provisioning launches.

Reservations start immediately before provisioning and end on recorded release or terminal prune confirmation. Time follows the local clock (including provisioning/cleanup) and excludes provider billing, VM uptime, and machines launched before budgeting or from another store.

If a machine stops outside Sortie, run `sortie rm ID` or `sortie prune --yes` (where eligible) to verify cleanup and close the reservation; failed cleanup keeps it active for retry. For provisioning interrupted before recording a resource handle, inspect the backend and operation journal before resolving.
