# tailnet rendezvous

Grok VM joins Tailscale tailnet as `<topic>`, serves `tailcat=<address>` via Tailscale Serve `:8467`; launcher reads `http://<topic>:8467/` via MagicDNS, restricted to Tailscale IPs (`100.64.0.0/10`, `fd7a:115c:a1e0::/48`) blocking external DNS redirect.

![The VM receives TS_AUTHKEY from the provider, joins the tailnet, and serves its address; Sortie reads port 8467 and connects via tailcat WireGuard.](../assets/diagrams/rendezvous-tailnet.svg)

## Setup

1. Auth key: reusable, ephemeral, pre-approved, tagged (e.g. `tag:sortie`), short expiry. ACL: deny `tag:sortie` outbound; allow launcher -> `tag:sortie:8467` only.
2. Save as Grok Cloud Agents **Runtime Secret** `TS_AUTHKEY` (VM env var, transcript-redacted; Sortie never reads/holds/sends value; per [secrets rule](../../AGENTS.md#secrets-and-remote-commands), prompt names `$TS_AUTHKEY` only).
3. Run Sortie on same tailnet w/ MagicDNS enabled.

## Launch

```sh
sortie doctor --all --backend=grok --profile=shell
sortie help rendezvous tailnet
sortie run --backend=grok --rendezvous=tailnet -d shell
```

`doctor --all`: local Tailscale/MagicDNS only (not Grok secret/VM reachability). Profile env files upload post-discovery over SSH (too late). No addr -> check Grok secret, MagicDNS, `:8467` access. Userspace Tailscale serves addr only: [Nomad](../profiles/nomad.md) workers still need private VM->server TCP 4647 (excluded by ACL above).

## Bootstrap

Downloads pinned Tailscale (`tailscaleVersion`, checksum `pkgs.tailscale.com`), runs rootless ephemeral `tailscaled --tun=userspace-networking --state=mem:`, joins `tailscale up --auth-key="$TS_AUTHKEY" --hostname=<topic>`, serves `tailscale serve --bg --http=8467 text:tailcat=<address>`. Missing `TS_AUTHKEY` retries then fails.

## Pros

Encrypted on tailnet (no public svc/relay reads); forging needs tailnet key (not just topic); no GitHub API/repo visibility.

## Cons

Needs Tailscale account, Grok secret, tailnet launcher; Grok-only (Antigravity lacks secret store); VM holds auth key -> VM shell access (provider/agent) can join nodes until expiry (mitigate via tags/ACLs); name collision (`<topic>-1`) -> timeout; SSH still uses tailcat (tailnet = addr only).

## Verification

`scripts/e2e/tailnet.sh` from repo root: 2 ephemeral clients join local test control server, guest serves synthetic addr, Sortie resolves MagicDNS + fetches `:8467` (temp module copy, may fetch test deps, no account/key/daemon). Unit: `TestTailnetPostCmd` (fake CLI), `TestTailnetWaitAddress` (fake Serve). [Live verification](../labs/live-verification.md).
