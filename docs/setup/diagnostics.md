# Diagnostics and cache

Run `sortie doctor` with the intended launch backend, profile and host. Failed checks exit 1. Warnings flag optional or unverified prerequisites.

```sh
sortie doctor --all --profile=shell
sortie -o json doctor --all --backend=ssh --host=user@worker --profile=shell
```

`--all` adds other backends, all cloud rendezvous methods, worker prerequisites, and optional local tools. `--provider=NAME` checks a provider binary; `--host=HOST` probes direct SSH (using your key and `known_hosts`) for Linux x86_64, required commands, and passwordless sudo for worker profiles. Cloud checks inspect local config/files only — verify account access, relay/ntfy reachability, and VM rendezvous separately. Worker env checks inspect the current shell; a launch `--env-file` can satisfy missing-key warnings.

`sortie cache ls` lists cached Sortie, Gauntlet, and Microagent release binaries for this platform (paths relative to Sortie cache); `cache prune` previews them and `--yes` rescans and removes them. `-o json` returns `action`, `dry_run`, `entries`, and `removed`.

Pause launches and updates before pruning. Pruning preserves partial downloads, session state, logs, locks, and managed Nomad data; removed binaries redownload on demand.
