# ntfy rendezvous

![The VM posts its tailcat address to a random ntfy.sh topic; Sortie polls every 5s, then connects over WireGuard.](../assets/diagrams/rendezvous-ntfy.svg)

```sh
sortie run --backend=grok -d --rendezvous=ntfy shell
```

Former default pre-[tailcat](tailcat.md). Bootstrap POSTs `tailcat=<address>` to `https://ntfy.sh/<topic>` (8 tries, backoff; shared rate-limited provider egress). Sortie polls 5s (`internal/ntfy`), rejects conflicting addrs.

**Pros:** no setup/account/repo visibility; plain HTTPS (no creds); persists for offline launcher.

**Cons:** topic = sole secret (prompt/topic readers + ntfy.sh operator can forge if sole report); public third-party dep + [limits](#limits).

## Limits

Per-IP [ntfy.sh limits](https://docs.ntfy.sh/publish/#limitations): 60-req burst (1/5s refill), 250 msgs/day. Polls count (1 waiting launch uses full refill; 2 exceed); repeated 429s ban IP >=1h (times out all ntfy launches). On 429, Sortie waits 1m. Timeouts while other sites work -> check <https://am-i-banned.ntfy.sh/> from same network; other channels unaffected.

## Troubleshooting

Outbound HTTPS to ntfy.sh both sides; `sortie doctor --all` local checks; never share topic. Conflicts block selection; never retry exposed topic; review session + [channels](README.md).
