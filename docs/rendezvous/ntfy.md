# ntfy rendezvous

![The VM posts its tailcat address to a random ntfy.sh topic. Sortie polls every five seconds, then connects over WireGuard.](../assets/diagrams/rendezvous-ntfy.svg)

```sh
sortie run --backend=grok -d --rendezvous=ntfy shell
```

This channel is the default without `--rendezvous`. The bootstrap POSTs `tailcat=<address>` to `https://ntfy.sh/<topic>` (8 tries with growing waits, since providers share rate-limited egress IPs). sortie polls the topic (`internal/ntfy`) and refuses a poll that carries two different addresses.

**Pros**
- No setup, no account, works with any repo visibility.
- Plain HTTPS from the VM; no credentials on either side.

**Cons**
- The topic is the only secret. Anyone who sees the prompt or the topic, and the ntfy.sh operator, can post an address; a fake address that arrives alone is accepted.
- Depends on a third-party public service and its rate limits.

## Troubleshooting

Both sides need outbound HTTPS to ntfy.sh. Use `sortie doctor --all` for local rendezvous diagnostics. Check service reachability and rate limits without sharing the session topic. A conflicting report prevents selection. Do not retry with an exposed topic; review the existing session and [other channels](README.md) before launching again.
