# Address discovery without ntfy, and profile end-to-end runs

Tested 2026-12-11 against Grok Cloud Agent VMs and local libvirt VMs.

## Address discovery without ntfy

A cloud VM reports its tailcat address to a random ntfy.sh topic (`internal/ntfy`). Anyone who learns the topic, or the ntfy operator, can post a different address, and the tailcat path checks no SSH host key ([threat model](../project/THREAT_MODEL.md) T2, B4, B6). Three model-free channels from the VM were tried.

| Channel | Result | Writers | Retries and resume |
|---|---|---|---|
| Git ref `refs/sortie/<topic>` pushed from the VM | works on Grok | holders of a push token for the repo | ref persists until sortie deletes it |
| Grok agent store (`/cursor/stores`, FUSE) | blocked | n/a | n/a |
| tailcat key generated on the launcher | works | n/a: the address is known before boot | address fixed from the start |

**Git ref.** Grok writes a GitHub App installation token into the VM's `~/.gitconfig` as `url.<token-url>.insteadOf` rules for every GitHub URL form, so a plain script pushes without the model. `git commit-tree` of the empty tree with message `tailcat=<address>`, pushed to `refs/sortie/probe-test`, was read back through `GET /repos/{repo}/git/ref/sortie/probe-test` and the commit API, then deleted with `DELETE /repos/{repo}/git/refs/sortie/probe-test`. The token is in the config key name, so `git config --get-regexp` prints it. It expired one hour after issue. The repo's workload can read it too, so a hostile workload could still post a fake address (T2 unchanged). Antigravity VMs were not checked for push credentials.

**Agent store.** The VM mounts `cursor-agent-store` at `/cursor/stores` (`self`, `user/canvases`) and can write there. `ListAgentStoreFiles`, `ReadAgentStoreFile` and `MintAgentStoreToken` all answered `Agent store sync is not enabled`, an account-side setting.

**Launcher-generated key.** `tailcat genkey --key=FILE --fixed-region` on the launcher printed the address. `tailcat serve --key=FILE --ssh-authorized-keys=... ssh` on the VM listened on that exact address, and `tailcat ssh ubuntu@<address>` reached it. The relay region is picked near the launcher (Tokyo, region 304, in the test), not near the VM. Delivering the key needs the boot terminal in the Grok environment, which stores a private key with Cursor; the [secrets rule](../../AGENTS.md) allows secret upload only over SSH. Overlapping launches for one repo get no boot terminal, so they would still need a rendezvous.

**Built** as `--rendezvous=gitref` (opt-in; ntfy stayed the default then). See [docs/rendezvous/gitref.md](../rendezvous/gitref.md).

## Replacing ntfy as the default

Researched and tested 2026-12-23, after launches from one busy host slowed down and then failed.

**Cause.** [ntfy.sh allows](https://docs.ntfy.sh/publish/#limitations) each IP address 60 requests at once, refilled at one per 5 seconds, and 250 messages a day. Its server counts polls as requests. Sortie polled every 5 seconds per launch, so one launch used the whole refill and two at once exceeded it. ntfy.sh [bans repeat offenders](https://docs.ntfy.sh/config/#banning-bad-actors-fail2ban) with fail2ban. Its ban checker reported this host banned for repeated rate-limit violations, and ports 80 and 443 of ntfy.sh timed out from it while other sites answered. The host's event files show the median time from provisioning to a started session:

| Day | Launches | Median |
|---|---|---|
| 2026-12-15 | 622 | 37 s |
| 2026-12-22 | 32 | 536 s |
| 2026-12-23 | 132 | 164 s |

The events record no failure reasons, so how many failed launches the ban caused is unknown.

**Alternatives.** Seventeen channels were compared from their documentation.

| Channel | Finding |
|---|---|
| tailcat listener in the launcher | Uses only the relays SSH needs. No polling, no account. Lives as long as the launch |
| Signed [pkarr](https://github.com/pubky/pkarr) records through a public relay | Runner-up. Keeps a limit per IP address, and the VM must sign |
| [GitHub ref](../rendezvous/gitref.md) | Needs a private repository, and polls use the [API quota](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api) |
| Cloudflare Worker, self-hosted ntfy | Need setup by every user |
| [iroh public relays](https://docs.iroh.computer/iroh-services/relays/public) | For development and hobby use only |
| Public MQTT brokers, webhook.site, patchbay.pub, Piping Server, magic-wormhole's mailbox, Nostr relays | Terms, captchas, quotas, no answer, or run by volunteers for another purpose |

**Built** as [`--rendezvous=tailcat`](../rendezvous/tailcat.md), the default until `boot` replaced it on Grok. `boot` uses it too and no longer needs ntfy. Between two processes on one host over the public relays, the listener was up in 1.3 s and a report took about 0.5 s.

Five Grok VMs tested it while ntfy.sh still blocked the host. Two launches on the default were ready in 39 and 37 s. The first `boot` launch installed its terminal and was ready through the agent in 44 s. After the build, two `boot` launches started at once, beside the second default one, were ready in 19 and 21 s, with SSH up 7 and 8 s after power-on. No Antigravity VM was tried.

## k0s worker

Two fresh Ubuntu 24.04 libvirt VMs on the default network: a controller-only k0s v1.37.3+k0s.0 (same pinned binary and SHA-256 as `profile_k0s.sh`) and a worker started with `sortie run -d --backend=ssh --host=ubuntu@<worker> --env-file=k0s.env k0s`.

- The worker went `Ready` in about 80 s; a busybox pod scheduled on it resolved `kubernetes.default.svc.cluster.local`.
- Before the fix, `sortie rm` left kube-proxy, kube-router, coredns, metrics-server and konnectivity running. On a rerun, k0s died by SIGPIPE writing to the log pipe `rm` had closed, and its orphaned containerd held `/run/lock/sortie-k0s-worker.lock` (seen in `/proc/locks`).
- After the fix (fc8527b, [k0s profile](../profiles/k0s.md)), `rm` stopped the worker and ran `k0s reset`: no k0s, containerd, pause, kube-proxy, kube-router or coredns process remained, both data dirs were removed and the lock was free. kube-proxy's iptables rules stay until reboot.

## Geekbench

Fresh Grok VMs, `sortie run -d --backend=grok geekbench`, unlicensed.

- Before the fix: Geekbench 6.7.1 exited 255 in Object Detection after 234,923 `munmap(): Cannot allocate memory` lines, with 15 GB free, at `vm.max_map_count` 65530. At 262144 it finished, but the profile refused the run: unlicensed Geekbench prints only its browser.geekbench.com URL, never scores, and that page sits behind a Cloudflare challenge.
- After the fix (caadaac, [Geekbench profile](../profiles/geekbench.md)), session 20261211-171833: exit 0, `raised vm.max_map_count from 65530 to 262144 for Geekbench`, no `munmap` errors, empty `errors` with `result_url` https://browser.geekbench.com/v6/cpu/19585974, and the limit back at 65530 after the run.

## Grok secrets API

Captured on 2026-12-12 from the Grok dashboard (`grok.com/dashboard/cloud-agents/secrets/personal`, which proxies `grok.com/dashboard/api/background-composer/<kebab-name>`), then replayed against `https://api2.cursor.sh/aiserver.v1.DashboardService/<Method>` with the grok CLI's own bearer token (`backend.rpc`), as JSON Connect calls. All four returned 200; the probe secrets were revoked and the final list was empty. None of these methods is in the grok CLI binary (agent-host 2.0.15), and `BackgroundComposerService/ListBackgroundComposerSecrets` returns 404.

| Method | Request body | Response |
|---|---|---|
| `ListBackgroundComposerSecrets` | `{"teamScope":false,"owner":{"user":true},"surface":1}` | `{"secrets":[{"id","name","createdAt","level":"BACKGROUND_COMPOSER_SECRET_LEVEL_INJECTED_SECRET","owner","surface":"BACKGROUND_COMPOSER_SECRET_SURFACE_CLOUD_AGENT"}]}`, `{}` when none; values never returned |
| `CreateBackgroundComposerSecretBatch` | `{"secrets":[{"name","value","level":2}],"teamScope":false,"owner":{"user":true},"scopedToRepos":[]}` | `{"results":[{"name","status":"STATUS_CREATED"}]}` |
| `UpdateBackgroundComposerSecret` | `{"id","name","teamScope":false,"owner":{"user":true},"scopedToRepos":[],"value","level":2}` | `{}` |
| `RevokeBackgroundComposerSecret` | `{"id","name","teamScope":false,"owner":{"user":true}}` | `{}` |

`level` 2 is the dashboard's "Runtime secret" (listed as `..._INJECTED_SECRET`); the other dashboard types were not captured. Empty `scopedToRepos` means all repositories. Undocumented API: it can change without notice.
