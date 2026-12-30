# Address discovery without ntfy, and profile end-to-end runs

2026-12-11, Grok Cloud Agent VMs & local libvirt VMs.

## Address discovery without ntfy

Cloud VM reports tailcat addr to random ntfy.sh topic (`internal/ntfy`). Anyone who knows the topic, or the ntfy operator, can post a different addr; tailcat checks no SSH host key ([threat model](../project/THREAT_MODEL.md) T2, B4, B6). 3 model-free channels tried:

- **Git ref `refs/sortie/<topic>`** (works on Grok; writers = repo push-token holders; persists until deleted): Grok writes GitHub App install token into `~/.gitconfig` `url.<token-url>.insteadOf` rules (covering every GitHub URL form) → model-free push. Empty-tree `git commit-tree` (`tailcat=<address>`) pushed to `refs/sortie/probe-test`, read via `GET /repos/{repo}/git/ref/sortie/probe-test` + commit API, deleted via `DELETE /repos/{repo}/git/refs/sortie/probe-test`. Token in config key (`git config --get-regexp` prints it), expires 1 h, workload-readable (T2 unchanged). Antigravity unchecked for push credentials. **Built** as `--rendezvous=gitref` (opt-in; [gitref.md](../rendezvous/gitref.md)).
- **Grok agent store (`/cursor/stores`, FUSE)** (blocked): mounts `cursor-agent-store` (`self`, `user/canvases`, writable), but `ListAgentStoreFiles`, `ReadAgentStoreFile`, `MintAgentStoreToken` all returned `Agent store sync is not enabled` (account setting).
- **Launcher-generated tailcat key** (works; addr fixed pre-boot): local `tailcat genkey --key=FILE --fixed-region` printed addr; `tailcat serve --key=FILE --ssh-authorized-keys=... ssh` on VM served that exact addr; `tailcat ssh ubuntu@<address>` connected. Pins relay near launcher (Tokyo, region 304), not VM. Delivering key via boot terminal stores private key w/ Cursor (violates SSH-only [secrets rule](../../AGENTS.md)); overlapping launches on 1 repo still need rendezvous.

## Replacing ntfy as the default

2026-12-23, after busy-host slowdowns/failures.

**Cause:** [ntfy.sh limits](https://docs.ntfy.sh/publish/#limitations) 60 burst/IP (1/5s refill), 250 msgs/day (counts polls); Sortie 5s poll consumed full refill for 1 launch, exceeded w/ 2. Repeat hits trigger [fail2ban](https://docs.ntfy.sh/config/#banning-bad-actors-fail2ban); ban checker confirmed host banned (ports 80/443 timed out while other sites answered). Event-file median provision→start (failure reasons omitted → ban-failure count unknown): 2026-12-15: 622 launches, 37 s; 2026-12-22: 32, 536 s; 2026-12-23: 132, 164 s.

**Alternatives** (17 compared from docs):
- **tailcat listener in launcher:** uses only SSH relays, no polling/account, lives w/ launch.
- **Signed [pkarr](https://github.com/pubky/pkarr) via public relay:** runner-up; IP limit, VM must sign.
- **[GitHub ref](../rendezvous/gitref.md):** needs private repo, polls use [API quota](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api).
- **Cloudflare Worker / self-hosted ntfy:** per-user setup.
- **[iroh public relays](https://docs.iroh.computer/iroh-services/relays/public):** dev/hobby only.
- **Public MQTT, webhook.site, patchbay.pub, Piping Server, magic-wormhole mailbox, Nostr relays:** terms, captchas, quotas, no answer, or volunteer-run.

**Built** as [`--rendezvous=tailcat`](../rendezvous/tailcat.md) (default until `boot` replaced it on Grok; `boot` uses it too, removing ntfy). Locally over public relays: listener 1.3 s, report ~0.5 s. 5 Grok VMs while ntfy banned: 2 default 39/37 s; 1st `boot` installed terminal, agent finished 44 s; post-build 2 simultaneous `boot` + 2nd default: 19/21 s (SSH up 7/8 s post-power-on). Antigravity untested.

## k0s worker

2 fresh Ubuntu 24.04 libvirt VMs (default net): controller-only k0s v1.37.3+k0s.0 (same pinned binary/SHA-256 as `profile_k0s.sh`) + worker via `sortie run -d --backend=ssh --host=ubuntu@<worker> --env-file=k0s.env k0s`.
- `Ready` ~80 s; busybox resolved `kubernetes.default.svc.cluster.local`.
- Pre-fix: `sortie rm` left kube-proxy, kube-router, coredns, metrics-server, konnectivity running; rerun killed k0s via SIGPIPE on closed log pipe, orphaned containerd held `/run/lock/sortie-k0s-worker.lock` (`/proc/locks`).
- Post-fix (`fc8527b`, [k0s profile](../profiles/k0s.md)): `rm` stopped worker + `k0s reset`, 0 k0s/containerd/pause/kube-proxy/kube-router/coredns procs, removed both data dirs, freed lock (kube-proxy iptables stay until reboot).

## Geekbench

Fresh Grok VMs, `sortie run -d --backend=grok geekbench` (unlicensed).
- Pre-fix: Geekbench 6.7.1 exit 255 in Object Detection after 234,923 `munmap(): Cannot allocate memory` (15 GB free, `vm.max_map_count` 65530). At 262144 it finished, but profile failed (unlicensed prints only Cloudflare-gated browser.geekbench.com URL, no scores).
- Post-fix (`caadaac`, [Geekbench profile](../profiles/geekbench.md), `20261211-171833`): exit 0, `raised vm.max_map_count from 65530 to 262144 for Geekbench`, 0 `munmap`, empty `errors`, `result_url` https://browser.geekbench.com/v6/cpu/19585974, restored to 65530.

## Grok secrets API

2026-12-12, captured from `grok.com/dashboard/cloud-agents/secrets/personal` (proxying `grok.com/dashboard/api/background-composer/<kebab-name>`), replayed as JSON Connect vs `https://api2.cursor.sh/aiserver.v1.DashboardService/<Method>` w/ grok CLI bearer (`backend.rpc`). All 4 returned 200; probe secrets revoked (empty list). Absent in grok CLI `agent-host` 2.0.15; `BackgroundComposerService/ListBackgroundComposerSecrets` = 404.

|Method|Request|Response|
|---|---|---|
|`ListBackgroundComposerSecrets`|`{"teamScope":false,"owner":{"user":true},"surface":1}`|`{"secrets":[{"id","name","createdAt","level":"BACKGROUND_COMPOSER_SECRET_LEVEL_INJECTED_SECRET","owner","surface":"BACKGROUND_COMPOSER_SECRET_SURFACE_CLOUD_AGENT"}]}`, `{}` if none; values never returned|
|`CreateBackgroundComposerSecretBatch`|`{"secrets":[{"name","value","level":2}],"teamScope":false,"owner":{"user":true},"scopedToRepos":[]}`|`{"results":[{"name","status":"STATUS_CREATED"}]}`|
|`UpdateBackgroundComposerSecret`|`{"id","name","teamScope":false,"owner":{"user":true},"scopedToRepos":[],"value","level":2}`|`{}`|
|`RevokeBackgroundComposerSecret`|`{"id","name","teamScope":false,"owner":{"user":true}}`|`{}`|

`level` 2 = "Runtime secret" (`..._INJECTED_SECRET`); other types uncaptured. Empty `scopedToRepos` = all repos. Undocumented/unstable.
