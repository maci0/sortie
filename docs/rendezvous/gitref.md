# Git ref rendezvous

![The VM pushes an address commit with its provider token; Sortie reads and deletes the ref via GitHub token, then connects over WireGuard.](../assets/diagrams/rendezvous-gitref.svg)

```sh
sortie doctor --all --backend=grok --profile=shell
sortie run --backend=grok --rendezvous=gitref -d shell
```

Bootstrap commits empty tree (`tailcat=<address>`) in throwaway repo, force-pushes `refs/sortie/<topic>` w/ provider git creds (Grok: GitHub App token in `url.<…>.insteadOf`), stderr discarded (no cred leak). Sortie polls `GET /repos/{repo}/git/ref/sortie/<topic>` via GitHub token (5s -> 30s; pauses <=1m if requested), reads msg, deletes ref. Delete failure warns w/ ref name + keeps topic in private session record; rollback/`rm`/`prune` retry.

Repo MUST be private (addr carries tailcat PSK; public refs world-readable). Preflight on all cloud profiles requires GitHub origin + local token reading metadata (public/unreadable fails pre-provision). VM needs push access; hidden refs visible to repo readers.

**Pros:** repo writers only, GitHub-hosted (no public notification svc); persists for offline launcher; reuses existing creds (launcher GitHub token, Grok VM push).

**Cons:** private repo required; temp hidden ref until delete/cleanup; VM workloads can read push token + forge addr (like prompt channels); Antigravity push creds unverified (fails -> timeout).

## Cleanup

Verify repo + exact ref from warning pre-manual delete. Never publish commit msg/addr. See [channels](README.md).
