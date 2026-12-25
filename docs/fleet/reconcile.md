# Compose fleet management

Define the fleet in `sortie.yaml`. Script services can opt into replacement. Pools bound desired size and replacement budgets.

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

`scale` records the desired replica count in local project state: scale-up launches missing slots; scale-down removes highest-numbered slots via ordinary removal (checking unpushed work and declared downloads). Partial scale-down keeps original session IDs for retry; older generations stay available. `compose up` launches missing desired slots (wake an idle pool by scaling >0). `restart` reruns current script sessions in place (or all active ones if service is omitted).

Services without a pool scale 0–256 (default 1 replica unless `replicas` or pool bounds set otherwise; `replicas: 0` starts none until scaled up). Keep manifest path (the project key), service names, and original `replicas` naming convention stable while sessions exist. `--file PATH` works before or after the action.

`compose events` prints a local event journal snapshot for the project (including pre-scale-down/removed sessions); `--follow` streams until interrupted. `-o json` before the command emits one structured object per batch.

## Replacement and idle pools

```sh
sortie reconcile --file sortie.yaml
sortie reconcile --file sortie.yaml --yes
sortie reconcile --file sortie.yaml --yes --watch --interval 1m
```

Preview is default (`--dry-run` forces it): validates local inputs and checks existing workers without provisioning or resuming. `--yes` launches missing workers and replaces terminal ones (valid exit code including 0 and `sortie stop`, provider stopped, or Grok archived/cancelled). Unreachable, uncertain, conflicting, or restart-monitored failed workers hold their slots.

Replacements get new session IDs/names; predecessors remain for logs, recovery, and cleanup (keep retired workers stopped while replacements run). A project lock serializes Compose mutations and reconcile passes; if an interrupted process leaves an empty `.lock` dir under `<state>/fleets/`, confirm no active process before deleting it.

Default replacement budget: 3 auto-attempts/slot (`max_replacements: 0` disables auto-replacement while allowing initial launch); failed attempts count once prepared and reserved. `max_per_pass` and `max_sessions` default to 256 (retained predecessors count toward `max_sessions` until removed). `max_parallel` defaults to 32 and caps `--parallel` (default 4). Limits are per-project; deferred launches run on later passes.

`idle_after` requires `reconcile: true` and `min: 0`: finished workers wait until every desired slot exits 0 and subsequent passes observe the same completed set for `idle_after` (missing/failed/unreachable workers disqualify). Reconcile saves target 0 and performs ordinary removal after rechecking exit markers; collection/removal failures keep the session for retry. Stop the watcher before planned maintenance.

`--watch` runs in foreground (default 1m interval), stopping on interrupt or error and skipping locked passes with a warning. It reloads local scale targets each pass, but manifest changes require restart; running workers keep their launch config.

Compose `ps`, `logs`, `wait`, and `down` include replacements. Replacement declared downloads append `.<session-id>`; scale-out slots added to an originally single-replica service append slot names. Use unique upload destinations on persistent SSH hosts. Removal verifies collected file and nested dir contents (for older receipts, move outputs aside and rerun `compose wait`).

## Saved templates

```sh
sortie compose --file sortie.yaml template save renderers
sortie compose template ls
sortie compose --template renderers config
sortie compose --template renderers up
sortie reconcile --template renderers
```

Saved templates store a local copy of the manifest with isolated project state (saving an existing name fails). Relative paths still resolve from cwd; setup scripts, uploads, and env files stay at their original paths.
