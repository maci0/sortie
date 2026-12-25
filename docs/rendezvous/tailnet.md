# tailnet rendezvous

The Grok VM joins your Tailscale tailnet as `<topic>` and serves `tailcat=<address>` via Tailscale Serve on port 8467; sortie on the same tailnet reads `http://<topic>:8467/` by MagicDNS, connecting only to Tailscale ranges (`100.64.0.0/10`, `fd7a:115c:a1e0::/48`) so external DNS cannot redirect it.

![The VM receives TS_AUTHKEY from the provider, joins the tailnet and serves its address. Sortie reads it over port 8467 and connects via tailcat WireGuard.](../assets/diagrams/rendezvous-tailnet.svg)

## Setup

1. Create a Tailscale auth key: reusable, ephemeral, pre-approved, tagged (e.g. `tag:sortie`), short expiry. Use an ACL denying `tag:sortie` outbound access and allowing only your launcher to reach `tag:sortie:8467`.
2. Save it as a **Runtime Secret** named `TS_AUTHKEY` in the Grok Cloud Agents dashboard (exposed as an env var on the VM, redacted from transcripts). Sortie never reads, holds, or sends it ([secrets rule](../../AGENTS.md#secrets-and-remote-commands): prompt names `$TS_AUTHKEY`, never its value).
3. Run sortie on the same tailnet with MagicDNS enabled so `<topic>` resolves.

## Launch

```sh
sortie doctor --all --backend=grok --profile=shell
sortie help rendezvous tailnet
sortie run --backend=grok --rendezvous=tailnet -d shell
```

Check local Tailscale/MagicDNS in `doctor --all` (cannot verify the Grok secret or VM reachability).

Profile env files upload over SSH after discovery, too late for this step. If no address arrives, check the Grok secret, MagicDNS, and launcher access to port 8467.

This userspace Tailscale serves only the address report: [Nomad](../profiles/nomad.md) workers still need a private route **from VM to server** on TCP 4647 (deliberately excluded by the ACL above).

## Bootstrap

The VM downloads pinned Tailscale (`tailscaleVersion`, checksum from pkgs.tailscale.com), runs `tailscaled --tun=userspace-networking --state=mem:` (rootless, ephemeral), joins via `tailscale up --auth-key="$TS_AUTHKEY" --hostname=<topic>`, and serves via `tailscale serve --bg --http=8467 text:tailcat=<address>`. Missing `TS_AUTHKEY` fails and retries until giving up.

## Pros

- Address stays on your tailnet (encrypted over relays); no public notification service or relay reads it.
- Only tailnet-admitted nodes can claim `<topic>` (forging requires a tailnet key, not just the topic).
- No GitHub API use or repo visibility requirement.

## Cons

- Requires a Tailscale account, Grok secret, and tailnet launcher; Grok only (Antigravity lacks a secret store).
- VM holds the auth key, allowing anyone with VM shell access (provider/agent) to join nodes until expiry — mitigate with tags and ACLs.
- Name collision renames the node (`<topic>-1`), causing sortie to time out.
- SSH still uses tailcat; tailnet carries only the address.

## Verification

Run `scripts/e2e/tailnet.sh` from repo root: two ephemeral clients join a local test control server, the guest publishes a synthetic address via Serve, and Sortie resolves MagicDNS and fetches port 8467 (uses a temp module copy; may fetch test deps; needs no account, auth key, or daemon).

`TestTailnetPostCmd` tests bootstrap with a fake CLI; `TestTailnetWaitAddress` uses a fake Serve endpoint. [Live verification](../labs/live-verification.md) tracks Grok setup.
