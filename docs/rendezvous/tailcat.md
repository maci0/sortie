# tailcat rendezvous

![Sortie opens a tailcat listener and puts its address in the prompt. The VM reports its own address to it, then Sortie connects over WireGuard.](../assets/diagrams/rendezvous-tailcat.svg)

```sh
sortie run --backend=grok --rendezvous=tailcat -d shell
```

Default on Antigravity (on Grok, default [boot](boot.md) uses it with an already-running SSH server). Before launch, Sortie opens a [tailcat](https://github.com/tailscale/tailcat) listener with a fresh random key, verifies relay reachability, and puts its address in the prompt. The VM starts SSH, connects via tailcat, and sends `tailcat=<address>`; Sortie replies `ok` and connects over SSH. Until `ok` arrives, the bootstrap retries 8 times with backoff.

Reports use the same Tailscale DERP relays as SSH (upgrading to direct paths when possible) without polling.

**Pros**
- No setup, account, or repo visibility requirement.
- No service beyond SSH's relays; each report is one short connection, so parallel launches do not exhaust an allowance.
- Only readers of the prompt can report; no relay or notification service can.

**Cons**
- Launcher must be online when the VM reports (8 tries span ~4 minutes). On Grok, Sortie can [read the address from the VM](README.md#what-the-channel-controls) later; elsewhere, [gitref](gitref.md) persists it.
- Listener address is the sole secret: anyone reading the prompt while waiting can forge an address (like an `ntfy` topic).

Older Sortie versions refuse this channel's session records.

## Limits on a report

One connection may send ≤4,096 bytes within 30s; other text is ignored. First address wins; a different address arriving before the first is read aborts launch. The listener accepts nothing else and closes when the wait ends.

## Troubleshooting

`start the tailcat listener for the VM's address` means this host reached no Tailscale relay; nothing launched (SSH would fail too). Allow outbound HTTPS to `tailcat.dev` and relays, or switch networks.

If the listener started but no address arrives, check agent output (refusal or VM unable to reach a relay); see [If launch stalls](README.md#if-launch-stalls).

`scripts/e2e/rendezvous.sh` tests the exchange and SSH login over public relays without a cloud VM.
