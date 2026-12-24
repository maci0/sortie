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

Scale records the exact desired replica count in the local project state. Scale-up starts missing slots; scale-down selects the highest-numbered slots for ordinary removal, which checks for unpushed work and declared downloads. A partial scale-down retains the original session IDs so the same command can retry. Older generations remain available. `compose up` starts missing desired slots. To wake an idle pool, explicitly scale it above zero. Restart reruns the current script sessions in place, or all active script sessions when the service is omitted.

A service without a pool can scale from 0 to 256. The manifest defaults to one replica unless `replicas` or a pool bound selects a different count; `replicas: 0` starts none until you scale up. Keep the manifest path, service names and original `replicas` naming convention stable while those sessions exist. Compose accepts `--file PATH` before or after the action. The project is keyed by the absolute manifest path.

`compose events` prints a snapshot of the local event journal for the project, including events for sessions recorded before Compose scale-down or removal. `--follow` prints new records until interrupted. Use `-o json` before the command for one structured result per batch.

## Replacement and idle pools

```sh
sortie reconcile --file sortie.yaml
sortie reconcile --file sortie.yaml --yes
sortie reconcile --file sortie.yaml --yes --watch --interval 1m
```

Preview is the default and `--dry-run` forces it. Preview validates local launch inputs and checks existing workers without provisioning or resuming them. `--yes` permits launching missing workers and replacing terminal ones. A worker is eligible for replacement after a valid exit code (including 0 and the status `sortie stop` produces), a provider's stopped status, or Grok's confirmed archived or cancelled state. Unreachable workers, uncertain states, conflicting records and failed workers with a running restart monitor hold their slots.

A replacement gets a new session ID and name. Its predecessor remains available for logs, recovery and deliberate cleanup. Leave retired workers stopped while their replacements are active. The project lock serializes Compose mutations and reconcile passes. If an interrupted process leaves the lock behind, confirm that no process is operating on the project before removing its empty `.lock` directory under the state directory's `fleets/`.

The local replacement budget defaults to three automatic attempts per slot. `max_replacements: 0` disables automatic replacement but allows the first launch. A failed replacement attempt counts once it has passed preparation and been reserved. `max_per_pass` and `max_sessions` default to 256. Retained predecessors count toward `max_sessions`; removal frees room. `max_parallel` defaults to 32 and caps the CLI's `--parallel` (default 4). Limits apply per project. Subsequent passes can fill capacity deferred by the launch limit.

`idle_after` requires a reconciled service with `min: 0`. A successful worker waits while the rest of its pool finishes. The pool is eligible for zero once every desired slot reports exit 0 and later passes observe the same set of completed sessions for the idle interval. Missing, failed or unreachable workers do not qualify. Reconcile saves the zero target and uses ordinary removal after rechecking the exit marker. A collection or removal failure preserves the session; retry reconcile after resolving it. Stop the watcher before planned maintenance.

Watch runs in the foreground, waits one minute between passes by default and stops on interruption or an operation error. A pass that finds the project locked by another command is skipped with a warning. Watch reads updated local scale targets each pass but loads a changed manifest only after a restart. Running workers keep their launch configuration.

Compose `ps`, `logs`, `wait` and `down` include replacements for known slots. Declared downloads for replacements gain a `.<session-id>` suffix. Scale-out slots added to an originally single-replica service append their slot name to the declared destination. Use unique upload destinations on persistent SSH hosts. Removal verifies the contents of collected files and nested directories. For older collection receipts, move the local outputs aside and run `compose wait` again to create a receipt with content checks.

## Saved templates

```sh
sortie compose --file sortie.yaml template save renderers
sortie compose template ls
sortie compose --template renderers config
sortie compose --template renderers up
sortie reconcile --template renderers
```

A saved template is a local copy of the manifest with its own project state, separate from the source file. Saving to an existing name fails. Relative paths still resolve from the invoking directory. Setup scripts, uploads, environment files and their contents stay at their original paths.
