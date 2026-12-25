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

Keep the default unless you need another property. Choose tailcat on Grok to leave the repository's Grok environment without a boot terminal, or to open SSH only after the agent agreed. Choose gitref when the launcher may be offline for minutes while the VM reports, the GitHub origin is private and the VM can push to it. Git ref preflight applies to every cloud profile. Avoid ntfy for more than one launch at a time: [its limits](ntfy.md#limits) lead to bans.

## What the channel controls

All post from the same bootstrap shell, run in the agent's first step (or at boot with `boot`), so no model writes the address. Whoever can post an address decides where sortie sends the deploy key and microagent config: the tailcat path checks no SSH host key, so the address alone authenticates the VM ([threat model](../project/THREAT_MODEL.md) T2, B4, B6).

On Grok, Sortie also reads tailcat's log on the VM through [Grok's API](../labs/grok-sidebar-api.md#vm-files), every 2 seconds and every 10 after 3 minutes, and takes the address that comes first, whichever channel you pick. A lost report or a restarted launcher then costs nothing. The API is undocumented. If it stops answering, the channel works alone.

The interface is `backend.Rendezvous` (`internal/backend/rendezvous.go`): `postCmd` is the shell the bootstrap runs to post, `WaitAddress` the launcher's wait. [Lab report](../labs/address-discovery-and-profile-e2e.md#address-discovery-without-ntfy) covers the channels tried, including the Grok agent store (blocked) a launcher-generated tailcat key ([deferred](../project/IDEAS.md#launcher-generated-tailcat-key)) and [other public services](../labs/address-discovery-and-profile-e2e.md#replacing-ntfy-as-the-default).

## If launch stalls

`sortie doctor --all --profile=shell` checks local prerequisites. Git ref launch preflight also verifies repository visibility. The address wait is 30 minutes, within the startup limit (15 minutes for `shell`). On Grok, the error ends with how far the VM got: `the VM has not started`, `the VM runs, but its SSH server has not started` or `the SSH setup has started, but tailcat has no address`. Check provider provisioning and bootstrap output first, then the selected channel's prerequisites. A missing address stops the launch before SSH and profile startup; a failure after SSH connects belongs to machine setup or the workload. Keep topics, address reports and raw session records private.

Check `sortie ps` before starting another VM. On Grok, `sortie recover --scan` lists untracked agents. Follow [recovery](../recovery.md) if cancellation left resources behind. `sortie recover ID` completes an interrupted address exchange. `sortie keepalive` does not.
