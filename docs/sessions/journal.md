# Operation journal

`sortie journal`: pending ops in state dir. `sortie -o json journal ID`: inspect one (name until removed, else numeric ID). Ops may still be running. Lifecycle: `sortie history ID`; saved state: `sortie inspect ID`.

## Interrupted provisioning

- `claimed`: ID reserved; deploy key `sortie ID` may exist.
- `provision_requested`: request may have reached backend. Handle present -> inspect. Missing (Grok/external provider) -> record kept, `rm` refused until [outcome stated](#unidentified-resources) (check provider by session ID + launch time).
  - Grok: saves agent ID pre-request (`sortie recover ID` connects; `sortie rm --force ID` releases). No handle = stopped pre-request, or older Sortie default title (`sortie recover --scan` finds Sortie-titled only). Stopped pre-topic save = unsent (`sortie rm ID` cleans).
  - Antigravity: handle derived from session ID (`sortie rm --force ID` releases).
- `setup`: session saved; setup/workload may have run. `sortie recover ID` records addr, leaves workload sessions in `setup`. Inspect/collect pre-`rm`.

Recovery never replays provisioning or starts workloads.

### Unidentified resources

Confirm identity/absence w/ provider + remove leftovers first; then `sortie journal --no-resource ID` (marks no machine, reverts op -> `claimed`) + `sortie rm ID`. Unverified by Sortie: missed provider VMs stay untracked (Grok agents end turn after 20m unconnected). Keep session/journal records if uncertain; see [manual recovery](../recovery.md) for out-of-band resource/deploy-key cleanup.

## Interrupted cleanup

Inspect, rerun `sortie rm ID`:
- `cleanup`: retries work/log checks.
- `drained` (done/skipped by rules): proceeds to release.
- `released`: skips drain/release, finishes cleanup.
- Pre-provisioning interrupt: direct to local + deploy-key cleanup.
- Stop between release & checkpoint: retries release w/ saved handle; external providers must [accept release after deletion](../backend/provider.md).

Guards:
- `sortie prune --yes`: forgets `cleanup` once Grok confirms archived/cancelled (keeps convo); refuses `drained` (`rm` must delete convo).
- `--force` drain checkpoint needs `--force` again to finish release; `--force` cannot override unidentified provisioning (only `sortie journal --no-resource ID`).
- Interrupted Gauntlet provisioning needs GitHub token to sweep deploy keys by title if key ID unsaved; if listing refused (no saved ID) or repo gone, `rm` finishes and names possibly remaining keys.

## Local records

- `<state>/journal/ID.json` (ID, created, phase, deploy-key sweep flag, force flag, target digest), atomic write+fsync; handles/creds stay in normal locations. Lifecycle events are historical, may be missing.
- Per-ID lock serializes provision/start/restart/rm; 2nd lock serializes pull (released on exit; lock files stay). Completed ops clear checkpoint; stop post-unlink may leave checkpoint + event history.
