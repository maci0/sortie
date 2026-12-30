# Rendezvous providers

Delivers unknown VM tailcat SSH addr to launcher (Grok/Antigravity). [SSH](../backend/ssh.md)/[provider](../backend/provider.md) get TCP endpoints directly (omit `--rendezvous`).

![The VM reports its tailcat address; Sortie waits for it and connects over WireGuard.](../assets/diagrams/rendezvous-overview.svg)

Select: `sortie run --rendezvous=NAME` (saved in session). `sortie recover ID` [resumes](../recovery.md#first-steps) pre-addr.

|Provider|Setup|Who can post|Model-free|Backends|
|-|-|-|-|-|
|[boot](boot.md) *(Grok def.)*|none (edits repo Grok env)|same as tailcat|yes (SSH w/o agent)|Grok|
|[tailcat](tailcat.md) *(agy def.)*|none|prompt readers during launch|yes|Grok; agy untested|
|[ntfy](ntfy.md)|none|topic holders, ntfy.sh operator|yes|Grok, agy|
|[gitref](gitref.md)|private GitHub origin, launcher token, VM push|repo push-token holders|yes|Grok lab-verified; agy push unverified|
|[tailnet](tailnet.md)|`TS_AUTHKEY` Grok secret; launcher on tailnet|tailnet auth-key holders|yes|Grok (unverified E2E)|

## Choose a channel

```sh
sortie help rendezvous tailcat
sortie run --backend=grok -d shell
```

Keep default unless needed: `tailcat` on Grok skips boot terminal / opens SSH post-agent-consent; `gitref` tolerates minutes-offline launcher on private VM-pushable GitHub origin (preflight on all cloud profiles). Avoid `ntfy` for concurrent launches ([limits](ntfy.md#limits) -> IP bans).

## What the channel controls

All post from bootstrap shell (step 1 or boot), never model-written. Any poster controls deploy key + microagent config target: tailcat checks no SSH host key, so addr authenticates VM ([threat model](../project/THREAT_MODEL.md) T2, B4, B6).

Grok also polls VM tailcat log via [Grok API](../labs/grok-sidebar-api.md#vm-files) (2s; 10s after 3m), taking first addr (absorbs lost reports/restarts). Undocumented and optional: if it stops answering, the selected channel works alone.

Interface: `backend.Rendezvous` (`internal/backend/rendezvous.go`: `postCmd`, `WaitAddress`). [Lab](../labs/address-discovery-and-profile-e2e.md#address-discovery-without-ntfy): Grok agent store (blocked), launcher-generated tailcat key ([deferred](../project/IDEAS.md#launcher-generated-tailcat-key)), [other public services](../labs/address-discovery-and-profile-e2e.md#replacing-ntfy-as-the-default).

## If launch stalls

`sortie doctor --all --profile=shell` (gitref checks repo visibility). Wait cap: 30m within startup limit (15m `shell`). Grok timeouts report: `the VM has not started`, `the VM runs, but its SSH server has not started`, or `the SSH setup has started, but tailcat has no address`, plus boot events (e.g. VM creating, failed `start`).

Check provisioning/bootstrap, then channel prereqs. Missing addr stops pre-SSH; post-SSH errors = setup/workload. Keep topics, reports, raw records private.

Check `sortie ps` (`sortie recover --scan` for untracked Grok agents). Post-cancel: [recovery](../recovery.md); `sortie recover ID` finishes addr exchange (`keepalive` does not).
