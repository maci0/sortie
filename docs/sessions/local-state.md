# Local storage and session recovery

```sh
sortie system df
sortie system orphans
sortie system prune
sortie system prune --yes
```

These commands use only local state and cache. `system prune-boot` changes the [Grok environment](../rendezvous/boot.md#remove-it).

- `system df` skips links and reports file counts and logical bytes for session records, saved logs, lifecycle events (including saved Grok usage readings), supervisor plans, managed Nomad state, Antigravity session logs and recognized release binaries. Only release binaries count as reclaimable. Logical sizes can differ from filesystem allocation.
- `system orphans` lists saved logs, dropped-work records, supervisor plans and Antigravity logs without a matching session filename. Corrupt records count as present. Artifacts can survive removal, so orphan status says nothing about machine existence. Use `sortie recover --scan` for untracked Grok agents.
- `system prune` previews recognized cached releases for this platform. `--yes` rescans and removes eligible binaries. Pause launches and updates because they may read the cache. Pruning preserves session records, orphaned artifacts, partial downloads, locks and managed service data. Sortie downloads missing releases on demand.

## Export, import and recover

```sh
sortie session export worker > worker.export.json
sortie session import worker.export.json
sortie session recover /path/to/private-backup/20261212-090000.json
```

- **Export** includes ID, name, backend, profile, creation time and selected connection and checkout metadata. It omits tailcat addresses, rendezvous topics, provider handles, launch arguments, local paths and credentials. Review host and repository metadata before sharing.
- **Import** registers the existing ID locally for direct SSH records without managed Nomad state or a deploy key. Import only trusted exports. Supply your own SSH credentials and a matching known host key. Recover launch arguments, local repo paths and scheduler state separately.
- **Full recovery**, including cloud and provider sessions, requires a private backup. `session recover` validates the original numeric `ID.json` through the session store. Use a regular file you own (Unix mode 0600). Protect sensitive connection data in native backups.

Import and recovery make no remote calls, refuse existing IDs or names and print only the restored ID in text mode. Verify target and state before running remote commands.
