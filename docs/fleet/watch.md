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

Watch reads the manifest at startup and selects the service's current SSH-addressable sessions on each pass, requiring at least one. It checks the source immediately, then waits two seconds between passes by default. Stop it with Ctrl-C; `--once` runs a single pass. Local paths resolve from the invoking directory.

Watch uses the same [checksum sync](sync.md) as `sortie sync`. Each pass compares file contents and owner execute permission. Changed files are uploaded and verified individually. Local deletions leave the remote copies in place. A failed pass reports the affected sessions and ends the watch; run it again to resume. Watch only transfers files: apply manifest changes and restart workloads separately.

With `-o json`, each reported pass emits a Compose `results` object. Continuous watch reports transfers and failures. A single pass also reports replicas with zero uploads.
