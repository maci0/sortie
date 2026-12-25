# Sync and build caches

`sortie sync ID LOCAL REMOTE` uploads a file or directory over SSH to a saved session. Directory contents go directly under `REMOTE`, including empty directories. The SSH login shell resolves relative paths. Use `~/` for the remote home directory.

```sh
sortie sync worker ./src '~/src'
sortie -o json sync worker ./src '~/src'
```

Sync compares SHA-256 and executable bit, uploads differing files whole, preserves remote-only entries, and rejects symlinks (including parents of `REMOTE`, e.g. `/tmp` on macOS), special files, and file/dir conflicts. Each file is verified before replacing its destination; on partial failure, rerun to finish. JSON output returns `id` and `uploaded` count. From Windows (no execute bit), existing remote execute bits are preserved and new files get none.

## Reuse a build cache

Declare remote cache directories in a Compose service's `cache` list. Sortie restores available snapshots before running setup scripts.

```yaml
services:
  worker:
    profile: shell
    cache:
      - ~/.cache/my-project/compiler
```

When the build is done, collect the declared directories from the saved session before removing its machine.

```sh
sortie cache-save worker
sortie -o json cache-save worker
```

Pass explicit paths to override the session's configuration or to collect from a session without declared caches.

```sh
sortie cache-save worker '~/.cache/my-project/compiler'
```

Cache paths must be distinct, non-overlapping remote subdirs with no symlinks in them or their parents. Relative paths are home-relative (`build-cache` ≡ `~/build-cache`). Collection skips missing dirs; restore skips existing destination dirs. JSON output returns `id` and `saved` paths.

Snapshots live under `builds/` in Sortie's cache dir (`$XDG_CACHE_HOME/sortie` or platform default), shared across sessions by normalized remote path — use project/toolchain-specific paths and only trusted reusable output. Collection and restore prune superseded snapshots, snapshots ≥30 days old (from save time), and entries beyond the newest 32 paths.

Workers need a Bash/Zsh login shell, GNU `mv`, `sha256sum`/`shasum`, and (for caches) `tar`. Like recursive `cp`, caches support only regular files and directories.
