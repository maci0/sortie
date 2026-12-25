# Rendezvous providers

Grok and Antigravity VMs start tailcat SSH servers with addresses unknown before launch. A rendezvous provider carries that address from the VM to the launcher. [SSH](../backend/ssh.md) and [provider](../backend/provider.md) sessions receive a TCP endpoint directly. Omit `--rendezvous` for those backends.

![The VM reports its tailcat address. Sortie waits for it, then connects to the VM over WireGuard.](../assets/diagrams/rendezvous-overview.svg)

Pick one per launch with `sortie run --rendezvous=NAME`. The session records it. `sortie recover ID` [continues a launch](../recovery.md#first-steps) that stopped before the address arrived.

| Provider | Setup | Who can post an address | Model-free | Backends |
|---|---|---|---|---|
| [boot](boot.md) (default on Grok) | none. Changes the repository's Grok environment | as with tailcat | yes, and starts SSH without the agent | Grok |
| [tailcat](tailcat.md) (default on Antigravity) | none | anyone who sees the prompt during the launch | yes | Grok. Antigravity untested |
| [ntfy](ntfy.md) | none | anyone who learns the topic, and the ntfy.sh operator | yes | Grok, Antigravity |
| [gitref](gitref.md) | private GitHub origin, launcher token and VM push access | holders of a push token for the repo | yes | Grok channel verified in the lab. Antigravity push access unverified |
| [tailnet](tailnet.md) | Tailscale auth key as a Grok runtime secret; launcher on the tailnet | nodes holding an auth key for your tailnet | yes | Grok (unverified end to end) |

## Choose a channel

```sh
sortie help rendezvous tailcat
sortie run --backend=grok -d shell
```

Keep the default unless you need another property: `tailcat` on Grok avoids adding a boot terminal or opens SSH only after the agent agrees; `gitref` tolerates an offline launcher for minutes when the GitHub origin is private and VM-pushable (preflight applies to every cloud profile). Avoid `ntfy` for concurrent launches: [its limits](ntfy.md#limits) trigger bans.

## What the channel controls

All post from the same bootstrap shell in the agent's first step (or at boot with `boot`), so no model writes the address. Anyone able to post an address controls where sortie uploads the deploy key and microagent config: tailcat checks no SSH host key, so the address alone authenticates the VM ([threat model](../project/THREAT_MODEL.md) T2, B4, B6).

On Grok, Sortie also polls tailcat's log on the VM via [Grok's API](../labs/grok-sidebar-api.md#vm-files) (every 2s, slowing to 10s after 3 minutes) and uses whichever address arrives first, absorbing lost reports or launcher restarts. This undocumented API is optional; if it stops answering, the selected channel works alone.

Interface: `backend.Rendezvous` (`internal/backend/rendezvous.go`: `postCmd` shell to post, `WaitAddress` launcher wait). [Lab report](../labs/address-discovery-and-profile-e2e.md#address-discovery-without-ntfy) covers channels tried, including Grok agent store (blocked), launcher-generated tailcat key ([deferred](../project/IDEAS.md#launcher-generated-tailcat-key)), and [other public services](../labs/address-discovery-and-profile-e2e.md#replacing-ntfy-as-the-default).

## If launch stalls

Run `sortie doctor --all --profile=shell` for local prerequisites (gitref preflight also checks repo visibility). Address wait caps at 30 minutes within the startup limit (15 minutes for `shell`). On Grok, timeout errors report how far the VM got: `the VM has not started`, `the VM runs, but its SSH server has not started`, or `the SSH setup has started, but tailcat has no address`. They add what Grok's boot events show, such as a VM still being created or a failed `start` command. Check provider provisioning and bootstrap output first, then channel prerequisites. Missing addresses stop launch before SSH/profile startup; post-SSH failures belong to machine setup or the workload. Keep topics, address reports, and raw session records private.

Check `sortie ps` before relaunching (`sortie recover --scan` lists untracked Grok agents). Follow [recovery](../recovery.md) after cancellation; `sortie recover ID` finishes an interrupted address exchange (`sortie keepalive` does not).
