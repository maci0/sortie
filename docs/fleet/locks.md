# Profile locks

Run `sortie lock bench` and copy its `profile_lock` line into the service that uses `profile: bench`. Commit the manifest so other launchers can verify the same profile content.

```sh
sortie lock bench
sortie lock ./scripts/worker.sh
sortie -o json lock paseo
```

For a custom profile, pass the script path, resolved from the current directory as Compose does. The command reads local content and emits a YAML field or a JSON object with a single `profile_lock` field.

The lowercase SHA-256 digest covers the profile name (`custom` for custom profiles), a NUL byte, and the exact script bytes. Built-in profiles hash the scripts embedded in the running Sortie executable. `compose config` and the commands that launch (`compose up`, `compose scale`, `compose rolling-update` and `reconcile`) check the lock when they read the manifest. A launch checks it again against the bytes it will upload. A mismatch stops the command: restore the locked script or use a Sortie build with the matching profile. Regenerate the lock after reviewing an intentional change.

A profile lock covers the script itself; shell has no script to lock. Use `lock` for local dependencies such as setup files and, for Gauntlet, `versions` to pin Gauntlet and microagent release tags. Pin images and external dependencies separately when available. The Paseo script still resolves the latest stable fork release on the worker.

[Reproducible workers](environments.md)
