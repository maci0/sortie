# Choose a backend

Sets machine supplier, transport, `rm` behavior. Order: `--backend=NAME` (pre-profile) > `SORTIE_BACKEND` > active [context](../setup/README.md) > YAML defaults > Grok.

|Backend|Prereqs|Endpoint|On `rm`|
|-|-|-|-|
|[Grok](grok.md)|Grok login, clean pushed GitHub branch, unencrypted SSH file key|[Rendezvous](../rendezvous/README.md) -> tailcat|VM released; conversation permanently deleted|
|[Antigravity](agy.md) *(exp.)*|`SORTIE_EXPERIMENTAL_AGY=1`, signed-in `agy`, local tmux, unencrypted SSH file key|Strict quotas (e.g. 15 envs); agent declined SSH in trials|Local CLI closes; check held remote conversation|
|[SSH](ssh.md)|`--host`, verified host key, SSH file key/agent|Direct TCP SSH|Host stays up; session dir removed|
|[Provider](provider.md)|Trusted `sortie-provider-NAME` on PATH, `--provider=NAME`, SSH file key/agent|TCP SSH + optional host key|`release HANDLE`|
|[RunPod](runpod.md)|`RUNPOD_API_KEY`, SSH file key/agent|Direct TCP SSH, `/exec`-pinned host key|Final usage saved; `DELETE /v2/pods/{id}` stops billing|

## Try a backend

Check backend + intended profile (default `doctor`: Gauntlet, adding GitHub + microagent prereqs). `doctor` never provisions; `--all` adds optional tools + other backends/rendezvous ([diagnostics](../setup/diagnostics.md)).

```sh
sortie help backend ssh
sortie doctor --backend=ssh --host=user@buildbox --profile=bench
sortie run --backend=ssh --host=user@buildbox -d --name trial bench
sortie wait trial
sortie logs --follow=false trial
sortie rm --dry-run trial
```

Save outputs, then `sortie rm trial` ([profiles](../profiles/README.md)). Launch confirms start only: check SSH readiness via `sortie health ID`, app health via workload client.

## Check a session

- `sortie ps -q -f backend=ssh`: list matching IDs, no fleet probe.
- `sortie inspect ID`: state, no new Grok turn (`sortie status ID` may resume).
- `sortie exec ID -- uname -a`: profile-independent SSH check.
- `sortie recover ID`: save reachable log / connect interrupted cloud launch ([recovery](../recovery.md) pre-forced `rm`).

No secrets in argv, labels, provider opts, cloud messages; use private worker env file. Cloud shell: copy files before `sortie rm --force ID`.
