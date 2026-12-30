# Diagnostics and cache

`sortie doctor` checks intended backend/profile/host; failures exit 1; warnings = optional/unverified prereqs.

```sh
sortie doctor --all --profile=shell
sortie -o json doctor --all --backend=ssh --host=user@worker --profile=shell
```

`--all`: adds other backends, all cloud rendezvous methods, worker prereqs, optional local tools. `--provider=NAME`: checks provider binary. `--host=HOST`: SSH-probes (key + `known_hosts`) for Linux x86_64, required commands, passwordless sudo (worker profiles). Cloud checks = local config/files only (verify account access, relay/ntfy reachability, VM rendezvous separately). Worker env checks current shell (`--env-file` can satisfy missing-key warnings).

`sortie cache ls`: cached Sortie/Gauntlet/Microagent release binaries for this platform (paths relative to Sortie cache). `cache prune`: preview; `--yes`: rescans + removes. `-o json`: `action`, `dry_run`, `entries`, `removed`.

Pause launches/updates before pruning. Preserves partial downloads, session state, logs, locks, managed Nomad data; removed binaries redownload on demand.
