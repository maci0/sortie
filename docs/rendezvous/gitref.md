# Git ref rendezvous

![The VM pushes an address commit with its provider token. Sortie uses its GitHub token to read and delete the ref, then connects over WireGuard.](../assets/diagrams/rendezvous-gitref.svg)

```sh
sortie doctor --all --backend=grok --profile=shell
sortie run --backend=grok --rendezvous=gitref -d shell
```

The bootstrap commits the empty tree with message `tailcat=<address>` in a throwaway repo and force-pushes it to `refs/sortie/<topic>` of the session's repo, using the push credentials the provider puts in the VM's git config (Grok: a GitHub App installation token in `url.<…>.insteadOf` rules). The push's stderr is discarded so a failure cannot print that credential into the agent's conversation. Sortie polls `GET /repos/{repo}/git/ref/sortie/<topic>` with its own GitHub token every 5 seconds, slowing to every 30 as the wait grows and pausing up to a minute when GitHub asks it to wait, reads the commit message, then deletes the ref. If deletion fails, Sortie warns with the ref name and keeps the topic in the private session record. Rollback, `rm` and `prune` retry deletion when cleaning up that session.

The repo must be private: the address carries tailcat's pre-shared key, and a public repo's refs are world-readable. For every cloud profile, preflight requires a GitHub origin and a local GitHub token that can read repository metadata. A public or unreadable repository stops the launch before provisioning. The VM still needs its own push access. A hidden ref is accessible to repository readers.

**Pros**
- Only repository writers can publish an address. GitHub hosts the ref and no public notification service is involved.
- The ref persists until Sortie deletes it, so a retried or resumed launch reads the same address.
- No new service: the launcher already holds a GitHub token, and Grok VMs already hold push credentials.

**Cons**
- Needs a private repo.
- Writes a hidden ref to the repo for the seconds between post and delete. An interrupted launch can leave the ref until session cleanup or manual deletion.
- The repo's own workload on the VM can read the push token and post a fake address, as it can read the prompt of the other channels.
- Antigravity VMs have not been checked for push credentials; without them the bootstrap's post fails and the launch times out.

## Cleanup

If deletion fails, verify the repository and exact ref named in the warning before removing that temporary ref. Never publish the commit message or address in a support report. See [the channel comparison](README.md).
