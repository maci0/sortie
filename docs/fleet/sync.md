# Sync and build caches

`sortie sync ID LOCAL REMOTE` uploads file/dir over SSH to a saved session. Dir contents go directly under `REMOTE` (incl. empty dirs). SSH login shell resolves relative paths; `~/` = remote home.

```sh
sortie sync worker ./src '~/src'
sortie -o json sync worker ./src '~/src'
```

Compares SHA-256 + execute bit; uploads differing files whole; preserves remote-only entries; rejects symlinks (incl. `REMOTE` parents, e.g. macOS `/tmp`), special files, file/dir conflicts. Verifies each file pre-replace; rerun on partial failure. JSON: `id`, `uploaded`. Windows (no `+x`): preserves existing remote `+x`, new files get none.

## Reuse a build cache

Declare remote cache dirs in Compose `cache` (restored before `setup`):

```yaml
services:
  worker:
    profile: shell
    cache:
      - ~/.cache/my-project/compiler
```

Collect before removing the machine:

```sh
sortie cache-save worker
sortie -o json cache-save worker
```

Override or collect undeclared paths explicitly:

```sh
sortie cache-save worker '~/.cache/my-project/compiler'
```

Paths MUST be distinct, non-overlapping remote subdirs, no symlinks in path or parents; relative = home-relative (`build-cache` ≡ `~/build-cache`). Collection skips missing dirs; restore skips existing dest dirs. JSON: `id`, `saved`.

Stored under `builds/` in Sortie cache dir (`$XDG_CACHE_HOME/sortie` or platform default), shared across sessions by normalized remote path; use project/toolchain-specific paths and trusted reusable output only. Collection/restore prune superseded snapshots, snapshots ≥30d old (from save time), and entries beyond newest 32 paths.

Worker reqs: Bash/Zsh login shell, GNU `mv`, `sha256sum`/`shasum`, `tar` (caches). Regular files/dirs only (like recursive `cp`).
