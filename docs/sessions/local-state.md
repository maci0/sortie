# Local storage and session recovery

```sh
sortie system df
sortie system orphans
sortie system prune
sortie system prune --yes
```

Local-only (`system prune-boot` modifies [Grok environment](../rendezvous/boot.md#remove-it)).

- `df`: skips links; counts + logical bytes (≠ disk alloc) for sessions, saved logs, lifecycle events (incl. Grok usage), the [audit log](audit.md), supervisor plans, managed Nomad state, Antigravity logs, recognized release binaries (only release binaries reclaimable).
- `orphans`: saved logs, dropped-work records, supervisor plans, Antigravity logs without matching session file (corrupt = present; artifacts ≠ live machine). Untracked Grok agents: `sortie recover --scan`.
- `prune`: previews cached releases for current platform; `--yes` rescans + deletes (pause launches/updates). Keeps sessions, orphans, partial downloads, locks, managed service data; missing releases redownload on demand.

## Export, import and recover

```sh
sortie session export worker > worker.export.json
sortie session import worker.export.json
sortie session recover /path/to/private-backup/20261212-090000.json
```

- **Export:** ID, name, backend, profile, created, selected conn/checkout metadata; omits tailcat addrs, rendezvous topics, provider handles, launch args, local paths, creds (still review host/repo pre-share).
- **Import:** direct SSH records only (no managed Nomad state/deploy key); trusted exports only; supply SSH creds + `known_hosts`, restore args/repo paths/scheduler state separately.
- **Full recovery** (incl. cloud/provider): private backup; `session recover` validates original numeric `ID.json` via session store (regular file, user-owned, Unix `0600`; protect conn data).

Import/recovery: no remote calls, reject existing IDs/names, text mode prints restored ID only. Verify state pre-remote cmds.
