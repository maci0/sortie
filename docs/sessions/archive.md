# Artifact archives

```sh
sortie archive save worker
sortie archive ls
sortie archive prune --older-than 7d
sortie archive prune --older-than 7d --yes
```

`archive save ID` copies a reachable session’s `artifacts/` over SSH into a separate private tar under `<state>/archive/` (files under `data/artifacts/` plus a retention record) and prints its directory and file name; `-o json` has the full `path`. Failed transfers publish nothing; save artifacts before releasing the machine.

`archive ls` includes removed sessions, showing local UTC save time (independent of remote timestamps).

`archive prune --older-than DUR` previews snapshots saved strictly before the positive duration cutoff (e.g. `48h`, `7d`); `--yes` deletes them. Considers only recognized snapshots directly in `archive/`, leaving exports, session records, and remote files untouched.

`-o json` returns `action`, `dry_run`, and `items` (`id`, `path`, `saved_at` UTC, `bytes`).
