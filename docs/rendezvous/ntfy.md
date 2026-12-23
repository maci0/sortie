# ntfy rendezvous

![The VM posts its tailcat address to a random ntfy.sh topic. Sortie polls every five seconds, then connects over WireGuard.](../assets/diagrams/rendezvous-ntfy.svg)

```sh
sortie run --backend=grok -d --rendezvous=ntfy shell
```

This channel was the default before [tailcat](tailcat.md). The bootstrap POSTs `tailcat=<address>` to `https://ntfy.sh/<topic>` (8 tries with growing waits, since providers share rate-limited egress IPs). sortie polls the topic every 5 seconds (`internal/ntfy`) and refuses a poll that carries two different addresses.

**Pros**
- No setup, no account, works with any repo visibility.
- Plain HTTPS from the VM; no credentials on either side.
- The message waits on the topic, so the launcher can be offline when the VM reports.

**Cons**
- The topic is the only secret. Anyone who sees the prompt or the topic, and the ntfy.sh operator, can post an address; a fake address that arrives alone is accepted.
- Depends on a third-party public service and its [limits](#limits).

## Limits

ntfy.sh [limits each IP address](https://docs.ntfy.sh/publish/#limitations) to a burst of 60 requests, refilled at one per 5 seconds, and to 250 messages a day. It counts polls, so one waiting launch uses the whole refill and two at once exceed it. Repeated refusals ban the address from ntfy.sh for an hour or more, and every launch from it then times out. After a refusal (HTTP 429) Sortie waits a full minute.

If connections to ntfy.sh time out while other sites answer, open <https://am-i-banned.ntfy.sh/> from the same network. Launches with another channel work during a ban.

## Troubleshooting

Both sides need outbound HTTPS to ntfy.sh. Use `sortie doctor --all` for local rendezvous diagnostics. Check service reachability and rate limits without sharing the session topic. A conflicting report prevents selection. Do not retry with an exposed topic; review the existing session and [other channels](README.md) before launching again.
