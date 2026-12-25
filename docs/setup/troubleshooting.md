# Troubleshooting Sortie

Start from the last error and session ID (if printed) to identify the failing stage before retrying.

| Symptom | What to check |
| --- | --- |
| Unexpected backend, host or provider | Run `sortie config validate` and `sortie context show`; compare with flags and `SORTIE_BACKEND`/`SORTIE_HOST`/`SORTIE_PROVIDER` ([precedence](README.md#backend-contexts)). |
| SSH needs `--host` or usable key | Pass real `--host=[user@]host[:port]`; check `SORTIE_SSH_KEY` or `ssh-add -l` and server authorization ([SSH setup](../backend/ssh.md)). |
| SSH refuses host key | Verify server fingerprint via a trusted channel and add it to `~/.ssh/known_hosts` for the exact endpoint/port ([SSH setup](../backend/ssh.md)). |
| External provider missing | Ensure `sortie-provider-NAME` is executable on `PATH`; check via `sortie doctor --backend=provider --provider=NAME --profile=shell` ([providers](../backend/provider.md)). |
| Cloud launch stalls awaiting address | Check provider provisioning, bootstrap output, and [rendezvous](../rendezvous/README.md#if-launch-stalls); run `sortie ps` before retrying to spot leftover sessions. |
| Profile exits or session unreachable | Run `sortie inspect ID`; read `sortie logs ID` (reachable) or `sortie logs --saved ID` (local). Follow [recovery](../recovery.md#first-steps) before removing. |

## Walk through an SSH preflight

Capture uses a local build in an empty temp home (no config, SSH key, or host), so preflight stops before connecting:

```sh
sortie config validate
sortie doctor --backend=ssh --profile=shell
```

![Terminal capture of Sortie config validation and an SSH preflight with a missing key and host.](../assets/terminal/ssh-preflight.svg)

1. **Config result:** built-in defaults pass validation even when backend-specific settings are missing.
2. **Failed checks:** Git and local dirs pass; missing SSH key and backend host fail (`doctor` exits 1).
3. **Probe real endpoint:** once key and `known_hosts` exist, run `sortie doctor --backend=ssh --host=user@worker --profile=shell` to probe the server ([scope](diagnostics.md)).
