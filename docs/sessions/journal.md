# Operation journal

`sortie journal` lists pending operations in the current state dir; `sortie -o json journal ID` inspects one session (`ID` may be a name until removed, then numeric ID only). Listed operations may still be running. Use `sortie history ID` for lifecycle events and `sortie inspect ID` for saved session state.

## Interrupted provisioning

- `claimed`: session ID reserved; a deploy key titled `sortie ID` may already exist.
- `provision_requested`: backend may have received the request. If a resource handle exists, inspect it. If none exists for Grok or an external provider, Sortie preserves the record and refuses removal until you [state the outcome](#unidentified-resources) (check provider records by session ID and launch time). Grok saves its agent ID before requesting the VM, so `sortie recover ID` can connect and `sortie rm --force ID` releases it. A Grok record without a handle comes from stopping before the request or from an older Sortie whose interrupted agent may still have its default title (`sortie recover --scan` finds only Sortie-titled agents). A Grok launch stopped before saving its topic sent no request and `sortie rm ID` cleans it up. Antigravity handles derive from the session ID, so `sortie rm --force ID` can release them.
- `setup`: provisioning returned and saved the session; setup or workload may have run. `sortie recover ID` records an interrupted launch's address and leaves workload sessions in this phase. Inspect and collect files before removing.

Recovery never replays provisioning or starts a workload.

### Unidentified resources

Verify the resource's identity or absence with the provider and remove leftovers first. Then run `sortie journal --no-resource ID` (records that no machine remains and returns the op to `claimed`) followed by `sortie rm ID`. Sortie cannot verify your statement: missed external-provider machines stay running untracked (Grok agents end their turn after 20m without connection). See [manual recovery](../recovery.md) for out-of-band resource/deploy-key cleanup; keep session and journal records while uncertain.

## Interrupted cleanup

After inspecting, rerun `sortie rm ID`: `cleanup` retries work/log checks; `drained` (drain finished or skipped by rules) proceeds to release; `released` skips drain/release and finishes remaining cleanup. Sessions interrupted before provisioning proceed straight to local and deploy-key cleanup. Stopping between release and its checkpoint retries release with the saved handle; external providers must [accept release after deletion](../backend/provider.md).

`sortie prune --yes` forgets `cleanup` sessions once Grok confirms archived/cancelled (keeping the conversation), but refuses `drained` sessions whose conversation `rm` must still delete.

Normal `rm` guards apply: a `--force` drain checkpoint requires `--force` again to finish release; `--force` cannot override an unidentified provisioning request (only `sortie journal --no-resource ID` can). Interrupted Gauntlet provisioning needs a GitHub token to sweep deploy keys by title if the key ID was unsaved; if GitHub refuses to list keys (with no saved key ID) or the repo is gone, `rm` finishes and names any key that may remain.

## Local records

Checkpoints live in `<state>/journal/ID.json` (ID, creation time, phase, deploy-key sweep flag, force flag, target digest), written and fsynced atomically; resource handles and credentials stay in their normal locations. Lifecycle events are historical and may be missing.

Per-ID locks serialize provision/start/restart/rm, and a second lock serializes pull (both released on process exit; lock files stay on disk). Completed ops clear their checkpoint; stopping after unlinking the session record may leave a checkpoint alongside event history.
