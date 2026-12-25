# Address discovery without ntfy, and profile end-to-end runs

Tested 2026-12-11 against Grok Cloud Agent VMs and local libvirt VMs.

## Address discovery without ntfy

A cloud VM reports its tailcat address to a random ntfy.sh topic (`internal/ntfy`). Anyone who learns the topic, or the ntfy operator, can post a different address, and the tailcat path checks no SSH host key ([threat model](../project/THREAT_MODEL.md) T2, B4, B6). Three model-free channels from the VM were tried.

| Channel | Result | Writers | Retries and resume |
|---|---|---|---|
| Git ref `refs/sortie/<topic>` pushed from the VM | works on Grok | holders of a push token for the repo | ref persists until sortie deletes it |
| Grok agent store (`/cursor/stores`, FUSE) | blocked | n/a | n/a |
| tailcat key generated on the launcher | works | n/a: the address is known before boot | address fixed from the start |

**Git ref.** Grok writes a GitHub App installation token into `~/.gitconfig` as `url.<token-url>.insteadOf` rules for every GitHub URL form, letting a script push model-free. `git commit-tree` of the empty tree (`tailcat=<address>`) pushed to `refs/sortie/probe-test` was read via `GET /repos/{repo}/git/ref/sortie/probe-test` + commit API and deleted via `DELETE /repos/{repo}/git/refs/sortie/probe-test`. The token lives in the config key name (`git config --get-regexp` prints it) and expired after 1h; workloads can read it too (T2 unchanged). Antigravity VMs were not checked for push credentials.

**Agent store.** VM mounts `cursor-agent-store` at `/cursor/stores` (`self`, `user/canvases`, writable), but `ListAgentStoreFiles`, `ReadAgentStoreFile`, and `MintAgentStoreToken` all returned `Agent store sync is not enabled` (account setting).

**Launcher-generated key.** `tailcat genkey --key=FILE --fixed-region` locally printed the address; `tailcat serve --key=FILE --ssh-authorized-keys=... ssh` on the VM served that exact address and `tailcat ssh ubuntu@<address>` connected. Relay region pins near the launcher (Tokyo, region 304), not the VM. Delivering the key requires a Grok boot terminal storing a private key with Cursor, violating the SSH-only [secrets rule](../../AGENTS.md); overlapping launches on one repo still need a rendezvous.

**Built** as `--rendezvous=gitref` (opt-in; ntfy stayed default then). See [docs/rendezvous/gitref.md](../rendezvous/gitref.md).

## Replacing ntfy as the default

Researched and tested 2026-12-23 after launches from one busy host slowed and failed.

**Cause.** [ntfy.sh limits](https://docs.ntfy.sh/publish/#limitations) each IP to 60 burst requests (refill 1/5s) and 250 messages/day, counting polls; Sortie's 5s poll per launch consumed the full refill for one launch and exceeded it with two. Repeat violations trigger [fail2ban](https://docs.ntfy.sh/config/#banning-bad-actors-fail2ban); the ban checker confirmed this host was banned (ports 80/443 to ntfy.sh timed out while other sites answered). Event-file median provisioning-to-start times:

| Day | Launches | Median |
|---|---|---|
| 2026-12-15 | 622 | 37 s |
| 2026-12-22 | 32 | 536 s |
| 2026-12-23 | 132 | 164 s |

Event files omit failure reasons, so ban-caused failure count is unknown.

**Alternatives** (17 channels compared from docs):

| Channel | Finding |
|---|---|
| tailcat listener in the launcher | Uses only the relays SSH needs. No polling, no account. Lives as long as the launch |
| Signed [pkarr](https://github.com/pubky/pkarr) records through a public relay | Runner-up. Keeps a limit per IP address, and the VM must sign |
| [GitHub ref](../rendezvous/gitref.md) | Needs a private repository, and polls use the [API quota](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api) |
| Cloudflare Worker, self-hosted ntfy | Need setup by every user |
| [iroh public relays](https://docs.iroh.computer/iroh-services/relays/public) | For development and hobby use only |
| Public MQTT brokers, webhook.site, patchbay.pub, Piping Server, magic-wormhole's mailbox, Nostr relays | Terms, captchas, quotas, no answer, or run by volunteers for another purpose |

**Built** as [`--rendezvous=tailcat`](../rendezvous/tailcat.md), default until `boot` replaced it on Grok (`boot` uses it too, removing ntfy). Locally over public relays, listener startup took 1.3 s and a report ~0.5 s.

Tested on 5 Grok VMs while ntfy.sh still blocked the host: 2 default launches ready in 39 and 37 s; first `boot` launch installed its terminal and finished via agent in 44 s; post-build, 2 simultaneous `boot` launches alongside the second default finished in 19 and 21 s (SSH up 7 and 8 s after power-on). No Antigravity VM tested.

## k0s worker

Two fresh Ubuntu 24.04 libvirt VMs on default network: controller-only k0s v1.37.3+k0s.0 (same pinned binary/SHA-256 as `profile_k0s.sh`) + worker via `sortie run -d --backend=ssh --host=ubuntu@<worker> --env-file=k0s.env k0s`.

- Worker `Ready` in ~80 s; busybox pod resolved `kubernetes.default.svc.cluster.local`.
- Pre-fix: `sortie rm` left kube-proxy, kube-router, coredns, metrics-server, and konnectivity running; on rerun, k0s died via SIGPIPE on the closed log pipe and orphaned containerd held `/run/lock/sortie-k0s-worker.lock` (`/proc/locks`).
- Post-fix (`fc8527b`, [k0s profile](../profiles/k0s.md)): `rm` stopped the worker and ran `k0s reset`, leaving zero k0s/containerd/pause/kube-proxy/kube-router/coredns processes, removing both data dirs, and freeing the lock (kube-proxy iptables stay until reboot).

## Geekbench

Fresh Grok VMs, `sortie run -d --backend=grok geekbench` (unlicensed).

- Pre-fix: Geekbench 6.7.1 exited 255 in Object Detection after 234,923 `munmap(): Cannot allocate memory` lines (15 GB free, `vm.max_map_count` 65530). At 262144 it finished, but the profile failed because unlicensed Geekbench prints only a Cloudflare-gated browser.geekbench.com URL without scores.
- Post-fix (`caadaac`, [Geekbench profile](../profiles/geekbench.md), session `20261211-171833`): exit 0, `raised vm.max_map_count from 65530 to 262144 for Geekbench`, 0 `munmap` errors, empty `errors`, `result_url` https://browser.geekbench.com/v6/cpu/19585974, limit restored to 65530.

## Grok secrets API

Captured 2026-12-12 from `grok.com/dashboard/cloud-agents/secrets/personal` (proxying `grok.com/dashboard/api/background-composer/<kebab-name>`) and replayed as JSON Connect calls against `https://api2.cursor.sh/aiserver.v1.DashboardService/<Method>` using the grok CLI bearer token (`backend.rpc`). All four returned 200; probe secrets were revoked leaving an empty list. None exist in grok CLI `agent-host` 2.0.15; `BackgroundComposerService/ListBackgroundComposerSecrets` returns 404.

| Method | Request body | Response |
|---|---|---|
| `ListBackgroundComposerSecrets` | `{"teamScope":false,"owner":{"user":true},"surface":1}` | `{"secrets":[{"id","name","createdAt","level":"BACKGROUND_COMPOSER_SECRET_LEVEL_INJECTED_SECRET","owner","surface":"BACKGROUND_COMPOSER_SECRET_SURFACE_CLOUD_AGENT"}]}`, `{}` when none; values never returned |
| `CreateBackgroundComposerSecretBatch` | `{"secrets":[{"name","value","level":2}],"teamScope":false,"owner":{"user":true},"scopedToRepos":[]}` | `{"results":[{"name","status":"STATUS_CREATED"}]}` |
| `UpdateBackgroundComposerSecret` | `{"id","name","teamScope":false,"owner":{"user":true},"scopedToRepos":[],"value","level":2}` | `{}` |
| `RevokeBackgroundComposerSecret` | `{"id","name","teamScope":false,"owner":{"user":true}}` | `{}` |

`level` 2 is the dashboard's "Runtime secret" (listed as `..._INJECTED_SECRET`); the other dashboard types were not captured. Empty `scopedToRepos` means all repositories. Undocumented API: it can change without notice.
