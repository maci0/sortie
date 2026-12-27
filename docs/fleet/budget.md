# Machine-hour and cost budget

`sortie budget` reports Sortie-managed machine reservation time, estimated USD spend (`estimated_usd`), live hourly burn rate (`burn_rate_usd_per_hour`), and per-backend breakdown (`by_backend`) since midnight UTC (active reservations included, overlapping counted separately). Grok, Antigravity, RunPod, and external providers count; SSH uses existing hosts and is excluded.

```sh
sortie budget
sortie -o json budget
sortie budget --daily-hours 24 --daily-usd 25 --max-active 4
sortie budget --daily-hours 0 --daily-usd 0 --max-active 0
```

All limits start disabled (`0` disables one), persist in the local session store, and apply to future launches (including parallel fleet launches). Updating one keeps the others.

- `--daily-hours`: blocks new reservations once UTC-day elapsed hours reach the cap (running machines continue). Resets at midnight UTC, with active reservations accruing to the new day.
- `--daily-usd`: hard launch guardrail blocking new reservations once UTC-day estimated USD spend reaches the cap (running machines continue).
- `--max-active`: blocks new reservations at that open count, including still-provisioning launches.

Reservations start immediately before provisioning and end on recorded release, RunPod `pause` (reopened on `resume`), or terminal prune confirmation. Local budget totals follow the local clock and each session's recorded hourly rate (`cost_per_hour`), excluding machines launched before budgeting or from another store. For exact RunPod pod billing (`/v2/billing/pods`), GPU/disk breakdown, and account balance, run `sortie usage [ID | --all]` ([RunPod backend](../backend/runpod.md#lifecycle-billing-and-cost-guardrails)).

If a machine stops outside Sortie, run `sortie rm ID` or `sortie prune --yes` (where eligible) to verify cleanup and close the reservation; failed cleanup keeps it active for retry. For provisioning interrupted before recording a resource handle, inspect the backend and operation journal before resolving.
