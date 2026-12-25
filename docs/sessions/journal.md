# Operation journal

Run `sortie journal` to list pending operations in the current state directory, or `sortie -o json journal ID` to inspect one session. `ID` can be a name until the session is removed, then it must be the numeric ID. A listed operation may still be running. Use `sortie history ID` for lifecycle events and `sortie inspect ID` for the saved session.

## Interrupted provisioning

- `claimed` means Sortie reserved the session ID. A deploy key may already exist under the title `sortie ID`.
- `provision_requested` means the backend may have received the request. If the session has a resource handle, inspect the existing resource. If there is no handle for Grok or an external provider, Sortie preserves the record and refuses removal until you [state the outcome](#unidentified-resources). Consult the provider's records using the session ID and launch time. A Grok launch saves its agent ID before it requests the VM, so `sortie recover ID` can connect to the VM and `sortie rm --force ID` releases it. A Grok record without a handle comes from a launch that stopped before the request or from an older Sortie version, whose interrupted agent may still have its default title: `sortie recover --scan` finds only recognizable Sortie titles. A Grok launch that stopped before saving its topic sent no request, and `sortie rm ID` cleans it up. An Antigravity handle follows from the session ID, so `sortie rm --force ID` can release it.
- `setup` means provisioning returned successfully and the session was saved. Setup or the workload may already have run. `sortie recover ID` records the address of an interrupted launch and leaves a workload session in this phase. Inspect the existing session and collect files before deciding whether to remove it.

Recovery never replays provisioning or starts a workload.

### Unidentified resources

Confirm the resource's identity or absence with the provider first and remove what the launch left there. Then run `sortie journal --no-resource ID`, which records your statement that no machine remains and returns the operation to `claimed`, and `sortie rm ID` to clean up the rest. Sortie cannot check the statement: an external provider's machine you missed keeps running untracked. A Grok agent is told to end its turn after 20 minutes without a connection. Follow the [manual recovery guidance](../recovery.md) if the resource or deploy key must be cleaned up outside Sortie. Preserve the session and journal records while the outcome is uncertain.

## Interrupted cleanup

After inspecting the session, rerun `sortie rm ID`. `cleanup` retries the existing work and log checks. `drained` means the drain step completed or the removal rules allowed skipping it; the retry proceeds to release. `released` skips drain and release and retries the remaining cleanup. A session interrupted before a provisioning request can proceed directly to local and deploy-key cleanup. If the process stopped between a release call and its checkpoint, the release may be retried with the same saved handle. External providers must [accept release after deletion](../backend/provider.md).

`sortie prune --yes` forgets a session in `cleanup` once Grok confirms its agent archived or cancelled, and keeps the conversation. It refuses one in `drained`, whose conversation `rm` still has to delete.

The usual `rm` protections apply. If a drain checkpoint was written under `--force`, pass `--force` again to complete its pending release. Force cannot override an unidentified provisioning request; only `sortie journal --no-resource ID` can. Interrupted Gauntlet provisioning requires a GitHub token so cleanup can search by deploy-key title even if the key ID never reached disk. If GitHub refuses to list the repository's keys and no key ID was recorded, or the repository is gone too, `rm` finishes and names the key that may remain.

## Local records

Checkpoints live in `journal/ID.json` under the Sortie state directory. They contain the ID, creation time, phase, whether a deploy-key sweep is required, whether cleanup used force, and a digest tying cleanup to its target. Resource handles and credentials stay in their existing locations. Sortie writes each checkpoint atomically and syncs it before continuing. Lifecycle events are for history and can be missing.

The per-ID lock is held while Sortie provisions, starts, restarts or removes a session, a second lock while it pulls one. Both are released when the process exits. Lock files remain so later processes use the same lock. Completed operations clear their checkpoint. If the process stops after removing the session record, a checkpoint can remain for inspection alongside the event history.
