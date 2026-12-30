# boot rendezvous

Repo Grok env starts SSH at boot pre-agent; addr arrives as [tailcat](tailcat.md). Grok default (`--rendezvous=tailcat` leaves SSH to agent).

```sh
sortie run --backend=grok -d shell
```

First launch adds `sortie-tailcat-HASH` terminal to personal Grok env + harmless `start` if absent (Grok runs terminals only w/ `start`, activating idle user terminals). Snapshot build ~3m; until ready or on boot failure, falls back to agent SSH (`tailcat`).

## Bootstrap

Terminal embeds SSH pubkey, random seed, date, standard bootstrap (shared across same key + version). VM derives topic from seed + pre-chosen agent ID, waits <=2m for `/tmp/TOPIC.listener` (written via [Grok API](../labs/grok-sidebar-api.md#vm-files) until consumed) w/ listener addr before starting SSH/reporting; unrelated VMs stay closed.

Agent gets `tailcat` prompt + 1 sentence noting boot may have started SSH; bootstrap reuses it, agent holds VM.

1 terminal/seed per pubkey + version (multi-machine safe). Every VM runs all terminals; only announced starts SSH. Other modes leave them intact; new key/version uses agent until next build. Renews date >30d (keeps seed); later Grok launches prune unrenewed >90d.

## If the agent declines

Profiles/`--setup`: connect, upload `--upload`, wait <=3m for hold (38-56s typical; skipped w/ `--message`). Decline -> [retry new agent](../backend/grok.md#if-ssh-setup-stops) pre-workload; undecided at 3m -> warn + proceed.

Plain `shell`: no wait; late decline keeps VM (no retry), `status`/`wait`/`keepalive`/attached warn Grok may recycle within minutes. Check detached shell via `sortie status ID` after ~3m. [Trials](../labs/grok-sidebar-api.md#trials): 0/40 declined; 1 instructed declined at ~90s.

## Remove it

```sh
sortie system prune-boot
sortie system prune-boot --yes
```

From repo checkout: lists terminals; `--yes` removes all (incl. other keys/machines) + Sortie's `start`. Applies next build; next `boot` reinstalls.

## Pros

- Fast SSH: [40 VMs](../labs/grok-sidebar-api.md#trials) 14-21s vs 36-109s (5 via agent).
- No per-launch env edits (safe for concurrent launches, `--replicas`, other modes).

## Cons

- Grok-only; undocumented agent ID file, env API, file API (agent fallback).
- SSH opens pre-agent: declined `shell` not replaced; other launches wait pre-workload.
- Pubkey + seed stored w/ Grok; listener file readable by VM procs (like prompt).
