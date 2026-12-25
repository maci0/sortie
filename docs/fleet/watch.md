# Create and watch a Compose service

Run `sortie compose init` to create `sortie.yaml`. At a terminal, init prompts for the service, profile and backend (plus a host for SSH); press Enter to accept the displayed value. With redirected input or JSON output, init uses the supplied options and defaults.

```sh
sortie compose init
sortie compose --file workers.yaml init --non-interactive --service build --profile shell --backend ssh --host builder.example
sortie compose --file workers.yaml config
```

The defaults are service `worker`, profile `shell` and backend `grok`. Init validates the service locally and preserves any existing manifest at the destination.

## Sync files to existing replicas

```sh
sortie compose watch worker ./src '~/src'
sortie compose --file workers.yaml watch --interval 5s build ./src '~/src'
sortie -o json compose watch --once worker ./src '~/src'
```

Watch loads the manifest at startup and targets the service's current SSH-addressable sessions each pass (requires ≥1), checking immediately then every 2s by default (Ctrl-C stops; `--once` runs once; local paths resolve from cwd).

Uses the same [checksum sync](sync.md) as `sortie sync` (compares content + owner execute bit, verifies each upload, leaves remote copies of locally deleted files). Failed passes report affected sessions and exit (rerun to resume). Transfers files only; apply manifest changes and restart workloads separately.

`-o json` emits one Compose `results` object per reported pass (continuous watch reports transfers/failures; `--once` also reports zero-upload replicas).
