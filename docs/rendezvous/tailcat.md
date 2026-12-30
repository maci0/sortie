# tailcat rendezvous

![Sortie opens a tailcat listener and puts its address in the prompt; the VM reports its address to it, then Sortie connects over WireGuard.](../assets/diagrams/rendezvous-tailcat.svg)

```sh
sortie run --backend=grok --rendezvous=tailcat -d shell
```

Antigravity default (Grok default [boot](boot.md) reuses it w/ pre-started SSH). Pre-launch opens [tailcat](https://github.com/tailscale/tailcat) listener (fresh random key), checks relay reachability, puts addr in prompt. VM starts SSH, sends `tailcat=<address>`; Sortie replies `ok`, connects SSH. Bootstrap retries 8x w/ backoff until `ok`. Uses Tailscale DERP relays (upgrades direct), no polling.

**Pros:** no setup/account/repo visibility; no svc beyond SSH relays, 1 short conn/report (parallel-safe); prompt readers only (relays/notification svcs cannot forge).

**Cons:** launcher must be online during report (8 tries ~4m; Grok can [read VM log](README.md#what-the-channel-controls) later; elsewhere [gitref](gitref.md)); listener addr = sole secret (prompt readers while waiting can forge, like `ntfy`).

Older Sortie refuses these session records.

## Limits on a report

<=4,096B within 30s/conn; other text ignored. First addr wins; conflicting second pre-read aborts launch. Closes when wait ends.

## Troubleshooting

`start the tailcat listener for the VM's address`: no reachable relay, nothing launched (SSH would fail too) -> allow outbound HTTPS to `tailcat.dev`/relays or switch network. Listener ok, no addr: check agent output (refusal/relay); [If launch stalls](README.md#if-launch-stalls). Test w/o VM: `scripts/e2e/rendezvous.sh`.
