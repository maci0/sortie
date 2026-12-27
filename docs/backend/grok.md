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

Run `sortie keepalive` in the foreground on an online host (takes multiple IDs/names; Ctrl-C before removal):

```sh
sortie keepalive --interval 10m desk
```

Follows Grok's update stream to reopen ended turns within ~10s (exponential backoff on rapid turn-ends) and polls every interval if the stream drops. Launches/follow-ups use `composer-2.5` with the single-command hold loop. If an agent declines or repeatedly fails to hold, `keepalive` switches that session to zero-token 5m `/proc/uptime` reads.

`sortie keepalive --no-turn desk` skips agent turns and reads `/proc/uptime` every 5m; add `--pause` (or run `sortie pause desk`) to end active turns and mark `no_hold`. For new launches, set `--no-hold`, `SORTIE_NO_HOLD=1`, or `no_hold: true` in `config.yaml`/`sortie.yaml` (`--hold` overrides). **Warning:** `--no-turn` keeps VMs awake only while `sortie keepalive` runs on an online host (printed at startup); without reads, Grok suspends idle VMs after ~15m (~10m after last read) even with background processes. In [testing](../labs/grok-sidebar-api.md#idle-vm), 5m and 10m reads held working/idle VMs for 4h (longest tried); default hold mode needs no host process.

`sortie inspect desk` checks without resuming; `sortie status desk` resumes idle hold-mode agents (or zero-token wakes `no_hold` VMs); `sortie pause`/`resume` switch modes explicitly. `--keep` only prevents release on workload exit. Alternative shell loop:

```sh
scripts/grok-keepalive.sh ID
```

Polls `sortie status` every 600s (`SORTIE_KEEPALIVE_SECONDS` overrides), inside the 12–15m idle suspension window ([re-measured](../labs/grok-sidebar-api.md#idle-vm): ~15m; follow-up restores SSH in ~2–3m).

Auth reads the 60-day `cursor::session` JWT in `~/.grok/auth.json` on each RPC without refreshing; on 401 expiry, run `grok login`.

Direct host-side follow-up: `POST https://api2.cursor.sh/aiserver.v1.BackgroundComposerService/AddAsyncFollowupBackgroundComposer` with `Authorization: Bearer <token>` and `{"bcId":AGENT,"followup":"Keepalive. Reply ok and end your turn."}` (5–10m keeps SSH up; 30m left hibernation gaps). VM process-line tokens (`--trace-auth-token` website OIDC JWT `aud: https://cursor.com`, `--auth-token`/`--pty-auth-token` local daemon) cannot call the composer API, but any VM process can read them ([token usage lab](../labs/grok-token-usage.md)).

## Release and recovery

`sortie rm` releases the VM and permanently deletes its conversation; cloud shells require `--force`. Copy files with `sortie cp` first, preview with `sortie rm --dry-run desk`, then confirm with `sortie rm --force desk`. Sortie saves the agent ID before requesting the VM, so `sortie rm --force ID` also releases an interrupted launch. If the local record is lost, `sortie recover --scan` lists untracked Sortie-named agents. Run `grok login` if auth expires.

Before installing locked dependencies, cloud setup honors `.bun-version` (Bun) and `.nvmrc`/`.node-version` (Node): exact `X.Y.Z`, ranges like `1.2` or `^1.2.3`, or Node LTS lines like `lts/*`, keeping a matching installed version or installing the newest match ([all accepted pins](../profiles/gauntlet.md)).

Sortie writes the repo's personal environment (`SetPersonalEnvironmentJson`): an `install` command caching pinned tailcat/Tailscale tarballs and running `toolchains.sh` for Builds snapshots, plus [boot rendezvous](../rendezvous/boot.md)'s terminal (and a `start` command if absent). Each launch sends its SSH bootstrap in the initial prompt. Grok may boot a snapshot predating the latest environment change. Grok runtime secrets reach the VM as env vars redacted from transcripts; sortie does not set them. Other dashboard calls (including secrets CRUD) are in the [dashboard API lab](../labs/grok-dashboard-api.md). Sortie also follows live agent status, reads Grok's boot events after a failed launch, and reads three VM files and writes one without SSH ([sidebar and machine API lab](../labs/grok-sidebar-api.md)); these undocumented routes all have fallbacks.

## Token usage

`sortie usage [--watch] [ID | --all]` tracks Grok agent token, cache, and launch vs follow-up overhead. When `CURSOR_API_KEY` (from [API Keys](https://grok.com/dashboard/api-keys)) is set, it reads exact counters and per-run overhead from the Cloud Agents API (`source=api`); without a key, it automatically estimates lower-bound step, launch, and follow-up tokens from `GetBackgroundComposerConversation` using your local Grok login (`source=conversation`). `--watch` prints deltas across wake-ups, and `rm` saves a final reading to `sortie history ID` before deleting the conversation.

Measured conversation lower bounds (`o200k_base`, [token usage lab](../labs/grok-token-usage.md#new-prompt-and-composer-25-2026-12-26)):

- **Without an external keepalive process (default hold mode, `composer-2.5`):** **~273–294 tokens** once at launch on default `boot` rendezvous (1 step, 79 input tokens waiting for `/tmp/tc.log` then holding, with automatic fallback to the full bootstrap on unbuilt snapshots; ~99.5% less than 0.36.0's ~60k), then **0 tokens/hour** while holding.
- **With `sortie keepalive --no-turn` running (`--no-hold` / `sortie pause`):** 0 recorded agent steps at launch when `boot` brings SSH up before pause (~75 tokens if the agent finishes before pause) and **0 tokens/hour** ongoing, while the `sortie` process stays up.

[Observed capacity](../labs/vm-benchmarks.md) · [Keepalive service](../labs/grok-tailscale-kubernetes.md#keep-grok-sessions-active)
