# Profile locks

Run `sortie lock bench` and copy its `profile_lock` line into the service that uses `profile: bench`. Commit the manifest so other launchers can verify the same profile content.

```sh
sortie lock bench
sortie lock ./scripts/worker.sh
sortie -o json lock paseo
```

For custom profiles, pass the script path (resolved from cwd like Compose). Outputs a YAML `profile_lock` line or JSON `{"profile_lock": ...}` from local content.

The lowercase SHA-256 hashes `<profile-name>\0<script-bytes>` (`custom` for custom profiles; embedded bytes for built-ins). `compose config` and launch commands (`compose up`, `scale`, `rolling-update`, `reconcile`) verify it on manifest load, and launches re-verify against uploaded bytes. On mismatch, restore the script, use a matching Sortie build, or regenerate after reviewing an intentional change.

Locks cover only the profile script (`shell` has none). Use `lock` for local dependencies (e.g. setup scripts), `versions` for Gauntlet/microagent tags, and pin images/external deps separately. Paseo still resolves the latest stable fork release on the worker.

[Reproducible workers](environments.md)
