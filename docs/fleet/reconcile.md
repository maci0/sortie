# Compose fleet management

Define fleets in `sortie.yaml`. Script services opt into replacement (`reconcile: true`); `pools` bound size/replacements; `provisioning` caps launches.

```yaml
services:
  worker:
    backend: provider
    provider: your-provider
    profile: ./worker.sh
    profile_name: queue-worker
    replicas: 2
    reconcile: true

pools:
  worker:
    min: 0
    max: 4
    max_replacements: 3
    idle_after: 15m

provisioning:
  max_per_pass: 2
  max_parallel: 2
  max_sessions: 8
```

## Scale and restart

```sh
sortie compose --dry-run scale worker=3
sortie compose --yes scale worker=3
sortie compose --dry-run restart worker
sortie compose --yes restart worker
sortie compose events
sortie compose --follow events
```

- `scale`: persists desired replicas in local project state. Up launches missing slots; down removes highest-numbered slots via ordinary removal (unpushed-work + declared-download checks). Partial scale-down keeps original session IDs for retry; older generations stay available.
- `compose up` launches missing desired slots (wake idle pool: scale >0). `restart` reruns current script sessions in place (all active if service omitted).
- Unpooled services scale 0–256 (default 1 unless `replicas`/pool sets otherwise; `replicas: 0` starts none until scaled up). Keep manifest path (project key), service names, original `replicas` naming convention stable while sessions exist. `--file PATH` works before/after action.
- `compose events`: local project journal snapshot (incl. pre-scale-down/removed); `--follow` streams until interrupt; leading `-o json` emits one structured object/batch.

## Replacement and idle pools

```sh
sortie reconcile --file sortie.yaml
sortie reconcile --file sortie.yaml --yes
sortie reconcile --file sortie.yaml --yes --watch --interval 1m
```

- Default = preview (`--dry-run` forces): validates local inputs, checks workers without provisioning/resuming. `--yes` launches missing + replaces terminal workers (valid exit incl. 0/`sortie stop`, provider stopped, Grok archived/cancelled). Unreachable, uncertain, conflicting, or restart-monitored failed workers hold slots.
- Replacements get new IDs/names; predecessors stay for logs/recovery/cleanup (keep retired stopped while replacements run). Project lock serializes Compose mutations + reconcile passes; empty `.lock` dir under `<state>/fleets/` after interrupt: confirm no active process before deleting.
- Per-project caps (deferred launches run later): `max_replacements` default 3 auto-attempts/slot (`0` disables auto-replace, allows initial launch; failed attempts count once prepared+reserved); `max_per_pass` & `max_sessions` default 256 (retained predecessors count toward `max_sessions` until removed); `max_parallel` default 32, caps `--parallel` (default 4).
- `idle_after`: needs `reconcile: true` + `min: 0`. Waits until all desired slots exit 0 and subsequent passes see the same completed set for `idle_after` (missing/failed/unreachable disqualify). Saves target 0, runs ordinary removal after rechecking exit markers; collection/removal failures keep session for retry. Stop watcher before planned maintenance.
- `--watch`: foreground (`1m` default interval), stops on interrupt/error, skips locked passes with warning. Reloads local scale targets each pass; manifest edits need restart; running workers keep launch config.
- Compose `ps`/`logs`/`wait`/`down` include replacements. Replacement declared downloads append `.<session-id>`; scale-out slots on originally single-replica service append slot names. Persistent SSH hosts need unique upload dests. Removal verifies collected files + nested dirs (older receipts: move outputs aside, rerun `compose wait`).

## Saved templates

```sh
sortie compose --file sortie.yaml template save renderers
sortie compose template ls
sortie compose --template renderers config
sortie compose --template renderers up
sortie reconcile --template renderers
```

Stores local manifest copy with isolated project state (existing name fails). Relative paths still resolve from cwd; setup/uploads/env files stay at original paths.
