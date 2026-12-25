# Git ref rendezvous

![The VM pushes an address commit with its provider token. Sortie uses its GitHub token to read and delete the ref, then connects over WireGuard.](../assets/diagrams/rendezvous-gitref.svg)

```sh
sortie doctor --all --backend=grok --profile=shell
sortie run --backend=grok --rendezvous=gitref -d shell
```

The bootstrap commits the empty tree with message `tailcat=<address>` in a throwaway repo and force-pushes to `refs/sortie/<topic>` using provider git credentials (Grok: GitHub App token in `url.<…>.insteadOf`), discarding stderr so failures cannot leak credentials into the transcript. Sortie polls `GET /repos/{repo}/git/ref/sortie/<topic>` with its GitHub token (5s, backing off to 30s; pausing ≤1m when GitHub asks), reads the commit message, and deletes the ref. If deletion fails, Sortie warns with the ref name and keeps the topic in the private session record; rollback, `rm`, and `prune` retry deletion.

The repo must be private: the address carries tailcat's pre-shared key, and public refs are world-readable. For every cloud profile, preflight requires a GitHub origin and local token able to read repo metadata (public or unreadable repos fail before provisioning). The VM still needs push access; hidden refs are visible to repo readers.

**Pros**
- Only repo writers can publish; GitHub hosts the ref with no public notification service.
- Persists until deleted, so the launcher may be offline when the VM reports.
- Uses existing credentials (launcher GitHub token, Grok VM push credentials).

**Cons**
- Requires a private repo.
- Leaves a temporary hidden ref between post and delete (or until cleanup/manual deletion after interruption).
- Workloads on the VM can read the push token and forge an address (as with prompt-based channels).
- Antigravity VM push credentials are unverified; without them the post fails and launch times out.

## Cleanup

On deletion failure, verify the repo and exact ref from the warning before removing it manually. Never publish the commit message or address in a support report. See [the channel comparison](README.md).
