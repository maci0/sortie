# Troubleshooting Sortie

Start from last error + session ID (if printed) to locate failing stage before retrying.

| Symptom | Check |
| --- | --- |
| Unexpected backend/host/provider | `sortie config validate`, `sortie context show`; compare flags + `SORTIE_BACKEND`/`SORTIE_HOST`/`SORTIE_PROVIDER` ([precedence](README.md#backend-contexts)). |
| SSH needs `--host` or usable key | Pass real `--host=[user@]host[:port]`; check `SORTIE_SSH_KEY` or `ssh-add -l` + server auth ([SSH setup](../backend/ssh.md)). |
| SSH refuses host key | Verify fingerprint via trusted channel; add to `~/.ssh/known_hosts` for exact endpoint/port. |
| External provider missing | Ensure `sortie-provider-NAME` executable on `PATH`; run `sortie doctor --backend=provider --provider=NAME --profile=shell` ([providers](../backend/provider.md)). |
| Cloud launch stalls awaiting address | Check provisioning, bootstrap output, [rendezvous](../rendezvous/README.md#if-launch-stalls); `sortie ps` pre-retry for leftover sessions. |
| Profile exits or session unreachable | `sortie inspect ID`; `sortie logs ID` (reachable) or `sortie logs --saved ID` (local). Follow [recovery](../recovery.md#first-steps) pre-removal. |

## Walk through an SSH preflight

Local build in empty temp home (no config/SSH key/host) stops pre-connect:

```sh
sortie config validate
sortie doctor --backend=ssh --profile=shell
```

![Terminal capture of Sortie config validation and an SSH preflight with a missing key and host.](../assets/terminal/ssh-preflight.svg)

1. **Config:** built-in defaults pass without backend settings.
2. **Failed checks:** Git + local dirs pass; missing SSH key + host fail (`doctor` exits 1).
3. **Probe real endpoint:** once key + `known_hosts` exist, run `sortie doctor --backend=ssh --host=user@worker --profile=shell` ([scope](diagnostics.md)).
