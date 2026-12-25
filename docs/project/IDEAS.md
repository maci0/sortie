# Ideas

## GitHub API access for Gauntlet workers

Deferred SSH forwarding of the host’s GitHub token for jobs requiring API access. Worker processes would inherit its permissions. The [Gauntlet profile](../profiles/gauntlet.md) copies Git author identity and microagent configuration while keeping the token on the host.

## Launcher-generated tailcat key

Deferred generating the VM's tailcat key on the launcher so its address is known before boot and needs no rendezvous. The [tailcat channel](../rendezvous/tailcat.md) instead keeps the launcher's key at home and sends the VM only an address. The proposed Grok boot terminal would store a private key with Cursor, outside the SSH-only secrets rule. [Lab report](../labs/address-discovery-and-profile-e2e.md#address-discovery-without-ntfy)

## Grok dashboard calls

Not built: sortie setting `TS_AUTHKEY` through `DashboardService/CreateBackgroundComposerSecretBatch` for `--rendezvous=tailnet`, and starting an environment Build (`TriggerEnvironmentBuild`) after it rewrites the install command, so the next VM boots with the cache. Both work with the grok CLI login but are undocumented. [Dashboard API lab](../labs/grok-dashboard-api.md)

## Keep a Grok VM awake without an agent turn

Not built: `sortie keepalive` starts an agent turn, which costs tokens. In one test, `GetMachine` and a file read through Grok's API woke a suspended VM and its SSH without a turn. Untested: whether regular reads prevent the suspension, and for how long Grok keeps a VM whose agent is idle. [Sidebar and machine API lab](../labs/grok-sidebar-api.md#idle-vm)
