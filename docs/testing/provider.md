# Local external provider end-to-end test

From checkout on Linux (prereqs: [local SSH tests](README.md)):

```sh
scripts/e2e/provider.sh
```

Offline build (no module downloads); puts fixture `sortie-provider-loopback` on temp `PATH` (returns ephemeral loopback SSH addr + host key). Generated client key, isolated state, private tmux socket; no cloud, sshd cfg, or host changes.

- **Lifecycle:** checks provision protocol, session ID, pubkey, repeated options; connects w/ provider host key, runs SSH script, reports machine + workload status; `rm` calls release w/ provisioned handle, clears local state + remote session dir.
- **Rollback:** returns early handle sans addr; launch fails pre-SSH, releases handle, removes local record.

Filter case:

```sh
scripts/e2e/provider.sh -run '^TestLocalProvider$/^early_handle_rollback$'
```
