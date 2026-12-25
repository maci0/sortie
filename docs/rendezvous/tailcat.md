# tailcat rendezvous

![Sortie opens a tailcat listener and puts its address in the prompt. The VM reports its own address to it, then Sortie connects over WireGuard.](../assets/diagrams/rendezvous-tailcat.svg)

```sh
sortie run --backend=grok --rendezvous=tailcat -d shell
```

This channel is the default on Antigravity. On Grok, the default [boot](boot.md) uses it with an SSH server that is already running. Before the launch, Sortie opens a [tailcat](https://github.com/tailscale/tailcat) listener with a new random key, checks that it answers over its relay and puts its address in the prompt. The VM starts its SSH server, connects to the listener with the same tailcat binary and sends `tailcat=<address>`. Sortie answers `ok` and connects over SSH. Until the answer arrives, the bootstrap tries 8 times with growing waits.

The report crosses the same Tailscale relays (DERP) as SSH, which switches to a direct path when one exists. The channel needs no polling: the address arrives when the VM sends it.

**Pros**
- No setup, no account, works with any repo visibility.
- No service beyond the relays SSH needs. Those are free, shared and rate limited, but a report is one short connection, so parallel launches do not use up an allowance.
- Only whoever sees the prompt can report an address. No relay or notification service can.

**Cons**
- The launcher must be online when the VM reports. The VM's 8 tries span about 4 minutes. On Grok, Sortie can [read the address from the VM](README.md#what-the-channel-controls) later. Elsewhere, [gitref](gitref.md) keeps it until Sortie reads it.
- The listener's address is the only secret. Anyone who reads the prompt while the launch waits can report a false address, as with an `ntfy` topic.

Older Sortie versions refuse the session records of this channel.

## Limits on a report

One connection may send 4,096 bytes within 30 seconds. Other text is ignored. The first address wins. A different one that arrives before Sortie reads the first stops the launch. The listener accepts nothing else and closes when the wait ends.

## Troubleshooting

`start the tailcat listener for the VM's address` means this machine reached no Tailscale relay; nothing was launched. SSH to the VM would fail too. Allow outbound HTTPS to `tailcat.dev` and the relays, or use another network.

If the listener started and no address arrives, check the agent's output: it may have declined, or the VM cannot reach a relay. See [If launch stalls](README.md#if-launch-stalls).

`scripts/e2e/rendezvous.sh` checks the exchange and an SSH login over the public relays without a cloud VM.
