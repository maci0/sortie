# tailnet rendezvous

The Grok VM joins your Tailscale tailnet as host `<topic>` and serves `tailcat=<address>` over Tailscale Serve on port 8467; sortie, running on a host in the same tailnet, reads `http://<topic>:8467/` by MagicDNS name. It connects only to Tailscale addresses (`100.64.0.0/10`, `fd7a:115c:a1e0::/48`), so no other DNS server can point the name at a host outside the tailnet.

![The VM receives TS_AUTHKEY from the provider, joins the tailnet and serves its address. Sortie reads it over port 8467 and connects via tailcat WireGuard.](../assets/diagrams/rendezvous-tailnet.svg)

## Setup

1. Make an auth key in the Tailscale admin console: reusable, ephemeral, pre-approved, tagged (for example `tag:sortie`), short expiry. An ACL that lets `tag:sortie` nodes reach nothing, and lets your launcher host reach `tag:sortie:8467`, limits what a leaked key buys.
2. Store it as a **Runtime Secret** named `TS_AUTHKEY` in the Grok Cloud Agents dashboard. Grok exposes it to the VM as an environment variable and redacts it from the agent's transcript. Sortie never reads, holds or sends it, so the [secrets rule](../../AGENTS.md#secrets-and-remote-commands) holds: the prompt names `$TS_AUTHKEY`, never its value.
3. Run sortie on a host in the same tailnet with MagicDNS on, so the bare name `<topic>` resolves.

## Launch

```sh
sortie doctor --all --backend=grok --profile=shell
sortie help rendezvous tailnet
sortie run --backend=grok --rendezvous=tailnet -d shell
```

Before launching, check the local Tailscale and MagicDNS result in `doctor --all`, which cannot verify the Grok runtime secret or VM reachability.

A profile env file arrives over SSH after discovery, too late to configure this step. If the address never arrives, check the Grok runtime secret, MagicDNS resolution and access from the launcher to port 8467.

The userspace Tailscale instance serves only the address report: a [Nomad](../profiles/nomad.md) worker still needs a private route **from the VM to the server** on TCP 4647. The discovery ACL above deliberately grants no such access.

## Bootstrap

The VM downloads the pinned Tailscale release (`tailscaleVersion`, checksum from pkgs.tailscale.com), runs `tailscaled --tun=userspace-networking --state=mem:` (no root; in-memory state makes the node ephemeral, so the tailnet drops it after the VM goes away), joins with `tailscale up --auth-key="$TS_AUTHKEY" --hostname=<topic>`, and serves the address with `tailscale serve --bg --http=8467 text:tailcat=<address>`. Without `TS_AUTHKEY` the post fails and the bootstrap retries, then gives up as with any rendezvous.

## Pros

- No notification service or public relay reads the address: it crosses only your tailnet, encrypted where Tailscale relays the traffic.
- Only nodes your tailnet admitted can claim the name `<topic>`: a forged report needs a key for your tailnet, not just the topic.
- No GitHub API use and no repo visibility requirement.

## Cons

- Needs a Tailscale account, a provider secret and the launcher on the tailnet; Grok only (Antigravity has no secret store, so the VM has no `TS_AUTHKEY`).
- The VM holds a tailnet auth key: anyone with a shell on the VM (the provider, the agent) can join more nodes with it until it expires. Use tags and ACLs to make such nodes worthless.
- If the name is taken, Tailscale renames the node (`<topic>-1`) and sortie waits until it times out.
- SSH still goes over tailcat; the tailnet carries only the address.

## Verification

Run `scripts/e2e/tailnet.sh` from the repository root. Two ephemeral Tailscale clients join a local test control server; the guest publishes a synthetic address through Serve, and Sortie resolves its short MagicDNS name and reads the address on port 8467. The runner uses a temporary copy of the module files, may download test dependencies and needs no account, auth key or system daemon.

`TestTailnetPostCmd` exercises the bootstrap with a fake CLI. `TestTailnetWaitAddress` uses a fake Serve endpoint. The [live verification record](../labs/live-verification.md) tracks Grok setup separately.
