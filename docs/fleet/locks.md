# Profile locks

`sortie lock bench` outputs YAML `profile_lock` (or `-o json`: `{"profile_lock": ...}`) from local content; copy into service, commit manifest. Custom profiles: pass script path (cwd-resolved like Compose).

```sh
sortie lock bench
sortie lock ./scripts/worker.sh
sortie -o json lock paseo
```

Lowercase SHA-256 of `<profile-name>\0<script-bytes>` (`custom` for custom; embedded bytes for built-ins). Verified on manifest load by `compose config`, `compose up`, `scale`, `rolling-update`, `reconcile`; launches re-verify uploaded bytes. On mismatch: restore script, match Sortie build, or review & regenerate.

Covers profile script only (`shell` has none). Use `lock` for local deps (e.g. setup scripts), `versions` for Gauntlet/microagent tags, pin images/external deps separately. Paseo still resolves latest stable fork release on worker.

[Reproducible workers](environments.md)
