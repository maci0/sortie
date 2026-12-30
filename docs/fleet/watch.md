# Create and watch a Compose service

`sortie compose init` creates `sortie.yaml`. TTY prompts for service, profile, backend (+ host for SSH); Enter accepts default. Redirected stdin or JSON uses flags + defaults (`worker`, `shell`, `grok`). Validates locally; preserves existing manifest.

```sh
sortie compose init
sortie compose --file workers.yaml init --non-interactive --service build --profile shell --backend ssh --host builder.example
sortie compose --file workers.yaml config
```

## Sync files to existing replicas

```sh
sortie compose watch worker ./src '~/src'
sortie compose --file workers.yaml watch --interval 5s build ./src '~/src'
sortie -o json compose watch --once worker ./src '~/src'
```

Loads manifest at startup; targets service's current SSH-addressable sessions each pass (requires ≥1). Checks immediately, then every `2s` default (`--interval`; Ctrl-C stops; `--once` runs once; local paths from cwd).

Uses `sortie sync` [checksum sync](sync.md) (content + owner `+x`, verifies each upload, keeps remote copies of locally deleted files). Failed pass reports affected sessions + exits (rerun to resume). Files only; apply manifest changes/restarts separately.

`-o json`: one Compose `results` object per reported pass (continuous: transfers/failures; `--once`: also zero-upload replicas).
