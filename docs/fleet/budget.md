# Machine-hour and cost budget

`sortie budget` reports Sortie-managed reservation hours, `estimated_usd`, `burn_rate_usd_per_hour`, and `by_backend` since midnight UTC (active included; overlapping counted separately). Counts Grok, Antigravity, RunPod, external providers; excludes SSH (existing hosts).

```sh
sortie budget
sortie -o json budget
sortie budget --daily-hours 24 --daily-usd 25 --max-active 4
sortie budget --daily-hours 0 --daily-usd 0 --max-active 0
```

Limits start disabled (`0` disables), persist in local session store, apply to future launches (incl. parallel fleets). Updating one keeps others.
- `--daily-hours`: blocks new reservations at UTC-day elapsed hours cap (running continue); resets midnight UTC, active accrue to new day.
- `--daily-usd`: hard guardrail blocking new reservations at UTC-day estimated USD cap (running continue).
- `--max-active`: blocks new reservations at open count (incl. still-provisioning).

Reservations start immediately pre-provisioning; end on recorded release, RunPod `pause` (reopened on `resume`), or terminal prune confirmation. Totals use local clock + per-session `cost_per_hour` (exclude pre-budgeting or other-store machines). Exact RunPod billing (`/v2/billing/pods`), GPU/disk breakdown, account balance: `sortie usage [ID | --all]` ([RunPod](../backend/runpod.md#lifecycle-billing-and-cost-guardrails)).

Externally stopped machine: `sortie rm ID` or `sortie prune --yes` (where eligible) verifies cleanup and closes reservation; failed cleanup keeps it active for retry. Interrupted pre-handle provisioning: inspect backend + operation journal before resolving.
