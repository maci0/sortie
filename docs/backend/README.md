# Choose a backend

The backend determines who supplies the machine, how Sortie connects and what `sortie rm` releases. Set `--backend=NAME` before the profile. Without it, Sortie uses `SORTIE_BACKEND`, the active [context](../setup/README.md), YAML defaults, then Grok.

| Backend | Before launch | Endpoint | After removal |
| --- | --- | --- | --- |
| [Grok](grok.md) | Grok login, clean pushed GitHub branch, unencrypted SSH file key | [Cloud rendezvous](../rendezvous/README.md), then tailcat | VM released and conversation permanently deleted |
| [Antigravity](agy.md) *(experimental)* | `SORTIE_EXPERIMENTAL_AGY=1`, signed-in `agy`, local tmux, unencrypted SSH file key | Strict agent-environment quotas (e.g. 15 environments) and the agent declined SSH setup in trials | Local CLI closes. Check for a held remote conversation |
| [SSH](ssh.md) | `--host`, verified host key, SSH file key or agent | Direct TCP SSH | Host stays up. Session directory is removed |
| [Provider](provider.md) | Trusted `sortie-provider-NAME` on PATH, `--provider=NAME`, SSH file key or agent | Provider returns a TCP SSH endpoint and optional host key | Provider receives `release HANDLE` |
| [RunPod](runpod.md) | `RUNPOD_API_KEY`, SSH file key or agent | Direct TCP SSH with `/exec`-pinned host key | Final usage saved; pod deleted (`DELETE /v2/pods/{id}`), stopping all billing |

## Try a backend

Check both the backend **and** intended profile (default doctor profile is Gauntlet, which adds GitHub and microagent prerequisites). Doctor probes existing services without provisioning a VM. `doctor --all` includes optional tools and other backend/rendezvous checks. See [diagnostics](../setup/diagnostics.md).

```sh
sortie help backend ssh
sortie doctor --backend=ssh --host=user@buildbox --profile=bench
sortie run --backend=ssh --host=user@buildbox -d --name trial bench
sortie wait trial
sortie logs --follow=false trial
sortie rm --dry-run trial
```

After saving results, run `sortie rm trial`. See the [profile guide](../profiles/README.md) for other workloads. Launch success only confirms the profile started: use `sortie health ID` for readiness over SSH and the workload's client for application checks.

## Check a session

- `sortie ps -q -f backend=ssh` lists matching IDs without a fleet-wide probe.
- `sortie inspect ID` checks state without requesting a new Grok turn. `sortie status ID` can resume a turn.
- `sortie exec ID -- uname -a` checks SSH independently of the profile.
- `sortie recover ID` saves a reachable log or connects to the VM of an interrupted cloud launch. See [recovery](../recovery.md) before forced removal.

Keep secrets out of command arguments, labels, provider options and cloud messages. Use a private worker env file for supported profiles. For a cloud shell, copy files out before explicitly authorizing destruction with `sortie rm --force ID`.
