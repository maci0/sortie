# Local storage and session recovery

```sh
sortie system df
sortie system orphans
sortie system prune
sortie system prune --yes
```

Local-only commands (`system prune-boot` modifies the [Grok environment](../rendezvous/boot.md#remove-it)).

- `system df`: skips links; reports file counts and logical bytes (may differ from disk allocation) for sessions, saved logs, lifecycle events (including Grok usage), supervisor plans, managed Nomad state, Antigravity logs, and recognized release binaries (only release binaries are reclaimable).
- `system orphans`: lists saved logs, dropped-work records, supervisor plans, and Antigravity logs without a matching session file (corrupt records count as present; surviving artifacts do not imply a live machine). Use `sortie recover --scan` for untracked Grok agents.
- `system prune`: previews cached releases for this platform; `--yes` rescans and deletes them (pause launches/updates while pruning). Preserves sessions, orphans, partial downloads, locks, and managed service data; missing releases redownload on demand.

## Export, import and recover

```sh
sortie session export worker > worker.export.json
sortie session import worker.export.json
sortie session recover /path/to/private-backup/20261212-090000.json
```

- **Export:** ID, name, backend, profile, creation time, and selected connection/checkout metadata; omits tailcat addresses, rendezvous topics, provider handles, launch args, local paths, and credentials (still review host/repo metadata before sharing).
- **Import:** registers direct SSH records locally (no managed Nomad state or deploy key); import only trusted exports, supply SSH credentials + matching `known_hosts`, and recover args/repo paths/scheduler state separately.
- **Full recovery:** (cloud/provider included) requires a private backup; `session recover` validates original numeric `ID.json` via the session store (regular file owned by you, Unix mode 0600; protect sensitive connection data).

Import and recovery make no remote calls, reject existing IDs/names, and print only the restored ID in text mode. Verify state before running remote commands.
