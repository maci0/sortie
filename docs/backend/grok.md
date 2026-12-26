# Grok cloud VM

![Sortie requests a VM. The cloud agent starts tailcat and publishes its address through rendezvous. Sortie waits for the address and connects over WireGuard.](../assets/diagrams/backend-grok.svg)

```sh
grok login
sortie doctor --backend=grok --profile=shell
sortie run --backend=grok --name desk -d shell
sortie inspect desk
sortie ssh desk
```

Use a clean, pushed GitHub branch and an unencrypted SSH file key. Sortie uses your local Grok login to start a Cloud Agent for the repo and branch. The VM starts tailcat with the launcher's public key and reports its WireGuard address via [rendezvous](../rendezvous/README.md): by default the repo's Grok environment starts it [at boot](../rendezvous/boot.md) (falling back to the agent on failure), `--rendezvous=tailcat` leaves it to the agent, `--rendezvous=ntfy` uses a random ntfy topic, `--rendezvous=gitref` uses a hidden ref in a private GitHub repo (preflight checks visibility for every profile), and `--rendezvous=tailnet` uses your tailnet (needs a `TS_AUTHKEY` runtime secret in the Grok dashboard). Sortie reads the address and connects over SSH. Never put secrets in `--message` (sent as prompt text).

## If SSH setup stops

If Grok errors before publishing the address, Sortie prints provider status and elapsed wait. An empty conversation and a failed conversation lookup give distinct diagnostics; neither establishes a provider timeout.

If the agent declines SSH or the session wait before the address arrives or before your workload starts, Sortie prints its reply, releases it, and retries with the same prompt on a new agent — up to 3 agents within the startup limit, never starting a retry >10 minutes after the first, and never re-asking the declining agent. A `shell` has no workload to wait for, so [a refusal after SSH is up](../rendezvous/boot.md#if-the-agent-declines) only warns. With `--message`, the first refusal ends the launch (the agent may already have acted on the message). Sortie recognizes `DECLINED` and [other refusal wording](../labs/grok-hold-prompt.md#how-agents-refuse) (e.g. "I will not run that bootstrap") unless the reply reports a failure. Ending a turn without running setup counts as declining regardless of wording; running setup and failing does not. To use your own server instead, see the [direct SSH guide](ssh.md) and check it first (e.g. `sortie doctor --backend=ssh --host=user@worker --profile=shell`).

Grok limits how fast agents start. When it answers `429`, Sortie repeats the same request up to four times, after 2, 4, 8 and 16 seconds or longer if Grok asks for it. It does not repeat a request that Grok may have accepted, or one over the plan's limit of running agents.

A `warning: Grok reports:` line during the launch is Grok's own. `No usable build for your environment, so this agent started on the default image without its setup.` means that SSH works, but what your environment's `install` command sets up is missing. Grok needs a finished build of the environment, which takes about 3 minutes after a change.

## Keep a detached VM reachable

Use the built-in foreground command on a host that stays online. It accepts multiple IDs or names. Stop it with Ctrl-C before removal.

```sh
sortie keepalive --interval 10m desk
```

It follows Grok's update stream and reopens ended turns within ~10s (exponentially backing off on rapid turn-ends) while polling every session each interval if the stream drops. Launches and follow-ups use `composer-2.5` and embed the exact single-command hold loop. If an agent declines to hold or ends its turn repeatedly without holding, `keepalive` switches that session to zero-token `/proc/uptime` reads (5m interval) instead of retrying indefinitely.

`sortie keepalive --no-turn desk` keeps the VM awake without agent turns, by reading `/proc/uptime` through Grok's API every 5 minutes; add `--pause` (or run `sortie pause desk`) to end active turns on existing sessions and mark them `no_hold`. For new launches, pass `--no-hold`, set `SORTIE_NO_HOLD=1`, or set `no_hold: true` in `config.yaml` or `sortie.yaml` (`--hold` overrides per launch). **Warning:** `--no-turn` only keeps VMs awake while that `sortie keepalive` process stays running on an online host (`keepalive --no-turn` prints this warning on startup). Without those periodic reads, Grok suspends an idle VM after about 15 minutes (or ~10 minutes after the last read), even if background processes are running on the VM, and work stops until something wakes it. In [testing](../labs/grok-sidebar-api.md#idle-vm) both 5- and 10-minute reads held working and idle VMs for 4 hours, the longest tried. While the agent runs its wait command (default hold mode, no external keepalive process required), the VM stays up without any process on your host.

Use `sortie inspect desk` to check without resuming, `sortie status desk` to allow resuming (or a zero-token wake on `no_hold` sessions), `sortie pause desk` to stop an active hold turn, or `sortie resume desk` explicitly. `--keep` controls release on workload exit; it cannot keep a sleeping host connected. A polling script is also included:

```sh
scripts/grok-keepalive.sh ID
```

It runs `sortie status` every 600s by default (`SORTIE_KEEPALIVE_SECONDS` overrides). The agent holds its turn with one command polling for release every 30s; the poll catches early turn ends. Experimentally, managed VMs lost SSH 12–15 minutes after composer idle ([measured again](../labs/grok-sidebar-api.md#idle-vm): about 15) and a follow-up restored SSH in ~2–3 minutes, so 600s stays within the idle window.

Sortie's login is the `cursor::session` 60-day JWT in `~/.grok/auth.json`, read on every RPC without refreshing. After expiry, `sortie status` and `sortie run` fail with 401 until `grok`/`cursor-agent` refreshes it or `grok login` runs.

Host-side keepalive can also be called directly: `POST https://api2.cursor.sh/aiserver.v1.BackgroundComposerService/AddAsyncFollowupBackgroundComposer` with `Authorization: Bearer <token>` and `{"bcId":AGENT,"followup":"Keepalive. Reply ok and end your turn."}`, which starts a turn, refreshes the idle timer, and may re-enter the release-polling hold. 30-minute pokes left a hibernation gap; 5–10 minutes keeps SSH reachable. Process-line tokens on a running VM cannot reach the composer API: `--trace-auth-token` is a website-scoped user OIDC JWT (`aud: https://cursor.com`), and `--auth-token`/`--pty-auth-token` are local-daemon credentials. Any VM process can read them, so treat the VM as holding a website-scoped user token ([token usage lab](../labs/grok-token-usage.md)).

## Release and recovery

`sortie rm` releases the VM and permanently deletes its conversation; cloud shells require `--force`. Copy files with `sortie cp` first, preview with `sortie rm --dry-run desk`, then confirm with `sortie rm --force desk`. Sortie saves the agent ID before requesting the VM, so `sortie rm --force ID` also releases an interrupted launch. If the local record is lost, `sortie recover --scan` lists untracked Sortie-named agents. Run `grok login` if auth expires.

Before installing locked dependencies, cloud setup honors `.bun-version` (Bun) and `.nvmrc`/`.node-version` (Node): exact `X.Y.Z`, ranges like `1.2` or `^1.2.3`, or Node LTS lines like `lts/*`, keeping a matching installed version or installing the newest match ([all accepted pins](../profiles/gauntlet.md)).

Sortie writes the repo's personal environment (`SetPersonalEnvironmentJson`): an `install` command caching pinned tailcat/Tailscale tarballs and running `toolchains.sh` for Builds snapshots, plus [boot rendezvous](../rendezvous/boot.md)'s terminal (and a `start` command if absent). Each launch sends its SSH bootstrap in the initial prompt. Grok may boot a snapshot predating the latest environment change. Grok runtime secrets reach the VM as env vars redacted from transcripts; sortie does not set them. Other dashboard calls (including secrets CRUD) are in the [dashboard API lab](../labs/grok-dashboard-api.md). Sortie also follows live agent status, reads Grok's boot events after a failed launch, and reads three VM files and writes one without SSH ([sidebar and machine API lab](../labs/grok-sidebar-api.md)); these undocumented routes all have fallbacks.

## Token usage

`sortie usage [--watch] [ID | --all]` tracks Grok agent token, cache, and launch vs follow-up overhead. When `CURSOR_API_KEY` (from [API Keys](https://grok.com/dashboard/api-keys)) is set, it reads exact counters and per-run overhead from the Cloud Agents API (`source=api`); without a key, it automatically estimates lower-bound step, launch, and follow-up tokens from `GetBackgroundComposerConversation` using your local Grok login (`source=conversation`). `--watch` prints deltas across wake-ups, and `rm` saves a final reading to `sortie history ID` before deleting the conversation.

Measured conversation lower bounds (`o200k_base`, [token usage lab](../labs/grok-token-usage.md#new-prompt-and-composer-25-2026-12-26)):

- **Without an external keepalive process (default hold mode, `composer-2.5`):** **~330–360 tokens** once at launch on default `boot` rendezvous (1 step, 120 input tokens waiting for `/tmp/tc.log` then holding, with automatic fallback to the full bootstrap on unbuilt snapshots; ~99.4% less than 0.36.0's ~60k), then **0 tokens/hour** while holding.
- **With `sortie keepalive --no-turn` running (`--no-hold` / `sortie pause`):** 0 recorded agent steps at launch when `boot` brings SSH up before pause (~115 tokens if the agent finishes before pause) and **0 tokens/hour** ongoing, while the `sortie` process stays up.

[Observed capacity](../labs/vm-benchmarks.md) · [Keepalive service](../labs/grok-tailscale-kubernetes.md#keep-grok-sessions-active)
