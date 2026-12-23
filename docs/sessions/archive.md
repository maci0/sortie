# Artifact archives

```sh
sortie archive save worker
sortie archive ls
sortie archive prune --older-than 7d
sortie archive prune --older-than 7d --yes
```

`archive save ID` copies a reachable session’s `artifacts/` over SSH. Each save prints the path of a separate private tar in the active Sortie state directory’s `archive/`. The tar holds files under `data/artifacts/` and a Sortie retention record. Failed transfers publish nothing. Save needed artifacts before releasing the machine.

`archive ls` includes snapshots of removed sessions. The UTC save date records local snapshot time, independent of remote timestamps.

`archive prune --older-than DUR` previews the snapshots saved strictly before the cutoff. Use a positive duration such as `48h` or `7d`; add `--yes` to delete the listed snapshots. Pruning considers only recognized snapshot files directly inside `archive/`, leaving user-selected export destinations, session records and remote files alone.

With `-o json` (for example, `sortie -o json archive ls`), the result contains `action`, `dry_run` and `items`. Each item contains the session `id`, local `path`, UTC `saved_at`, and archive size in `bytes`.
