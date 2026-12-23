# Diagnostics and cache

Run `sortie doctor` with the intended launch backend, profile and host. Failed checks exit 1. Warnings flag optional or unverified prerequisites.

```sh
sortie doctor --all --profile=shell
sortie -o json doctor --all --backend=ssh --host=user@worker --profile=shell
```

`--all` adds the other backends, every cloud address discovery method,
worker prerequisites and optional local tools. Use `--provider=NAME` to check
a provider executable and `--host=HOST` to probe a direct SSH server. The
SSH probe uses your configured key and known hosts to check Linux
x86_64, command availability and noninteractive sudo for worker profiles.
Cloud checks use local files and configuration. Check account access,
relay or ntfy reachability and VM-side rendezvous separately. Worker environment
checks use the current shell; an env file supplied at launch can satisfy
missing-key warnings.

`sortie cache ls` lists downloaded Sortie, Gauntlet and Microagent release
binaries for this platform. `sortie cache prune` previews the same
entries; `--yes` rescans the cache and removes them. Paths are relative
to the Sortie cache. With `-o json`, the result includes `action`,
`dry_run`, `entries` and `removed`.

Pause local launches and updates before pruning because they may read cached releases.
Pruning preserves partial downloads, session state, logs, locks and managed
Nomad data. Sortie downloads removed binaries on demand.
