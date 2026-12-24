# Sync and build caches

`sortie sync ID LOCAL REMOTE` uploads a file or directory over SSH to a saved session. Directory contents go directly under `REMOTE`, including empty directories. The SSH login shell resolves relative paths. Use `~/` for the remote home directory.

```sh
sortie sync worker ./src '~/src'
sortie -o json sync worker ./src '~/src'
```

Sync compares each file's SHA-256 and executable status, uploads whole files that differ and preserves remote-only entries. It rejects symlinks (also in the parents of `REMOTE`, such as `/tmp` on macOS), special files and file/directory conflicts. Each changed file is verified before it replaces the destination. A failure can leave earlier files updated; rerun the same command to finish. JSON output includes the resolved session `id` and the number of files `uploaded`. Windows reports no executable permission, so from there `sync` keeps that of the remote file, and new files get none.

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

Cache paths must name distinct, non-overlapping remote subdirectories. They and their parents must not be symlinks. Relative cache paths are home-relative, so `build-cache` and `~/build-cache` use the same snapshot. Missing directories are skipped during collection. Restore skips a destination directory that already exists. JSON output includes the session `id` and the configured or explicit paths that were `saved`.

Snapshots live in `builds/` under the Sortie cache directory (`$XDG_CACHE_HOME/sortie` when set, else the platform's user cache directory). Snapshots are shared across sessions on the same client and keyed by normalized remote path. Use project- and toolchain-specific paths, and collect only trusted build output that is safe to reuse on another machine. Collection and restore prune superseded snapshots, snapshots at least 30 days old, and entries beyond the newest 32 paths. Age counts from when a snapshot was saved.

The worker needs a Bash- or Zsh-compatible login shell, GNU `mv` and either `sha256sum` or `shasum`. Cache transfers also use `tar`. Like recursive `cp`, caches support regular files and directories.
