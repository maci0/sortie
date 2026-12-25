# ntfy rendezvous

![The VM posts its tailcat address to a random ntfy.sh topic. Sortie polls every five seconds, then connects over WireGuard.](../assets/diagrams/rendezvous-ntfy.svg)

```sh
sortie run --backend=grok -d --rendezvous=ntfy shell
```

This was the default before [tailcat](tailcat.md). Bootstrap POSTs `tailcat=<address>` to `https://ntfy.sh/<topic>` (8 tries with backoff, as providers share rate-limited egress IPs). Sortie polls every 5s (`internal/ntfy`) and rejects conflicting addresses.

**Pros**
- No setup, account, or repo visibility requirement.
- Plain HTTPS from the VM; no credentials needed.
- Persists on the topic, so the launcher may be offline when the VM reports.

**Cons**
- Topic is the sole secret: anyone seeing the prompt/topic, plus the ntfy.sh operator, can forge an address (accepted if it arrives alone).
- Depends on a public third-party service and its [limits](#limits).

## Limits

ntfy.sh [limits each IP](https://docs.ntfy.sh/publish/#limitations) to a burst of 60 requests (refill 1/5s) and 250 messages/day. Polls count, so one waiting launch consumes the full refill and two exceed it; repeated 429s ban the IP for ≥1 hour (timing out all ntfy launches). After HTTP 429, Sortie waits 1 minute.

If ntfy.sh times out while other sites respond, check <https://am-i-banned.ntfy.sh/> from the same network. Other channels still work during a ban.

## Troubleshooting

Both sides need outbound HTTPS to ntfy.sh. Use `sortie doctor --all` for local checks; check reachability and rate limits without sharing the session topic. Conflicting reports block selection; never retry an exposed topic — review the session and [other channels](README.md) before relaunching.
