# Artifact archives

```sh
sortie archive save worker
sortie archive ls
sortie archive prune --older-than 7d
sortie archive prune --older-than 7d --yes
```

- `save ID`: SSH-copies reachable `artifacts/` -> private tar in `<state>/archive/` (`data/artifacts/` + retention record); prints dir/file (`-o json`: full `path`). Atomic (failed transfer publishes nothing); save pre-release.
- `ls`: incl. removed sessions; local UTC save time (not remote mtime).
- `prune --older-than DUR`: previews snapshots saved strictly before positive `DUR` (`48h`, `7d`); `--yes` deletes. Direct recognized snapshots in `archive/` only; exports/sessions/remote untouched.
- `-o json`: `action`, `dry_run`, `items` (`id`, `path`, `saved_at` UTC, `bytes`).
