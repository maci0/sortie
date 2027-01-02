# Grok cloud VM

![Sortie requests a VM; the cloud agent starts tailcat and publishes its address through rendezvous, and Sortie connects over WireGuard.](../assets/diagrams/backend-grok.svg)

```sh
grok login
sortie doctor --backend=grok --profile=shell
sortie run --backend=grok --name desk -d shell
sortie inspect desk
sortie ssh desk
```

Prereqs: local Grok login, clean pushed GitHub branch, unencrypted SSH file key. Starts Cloud Agent for repo/branch; VM starts tailcat w/ launcher pubkey, reports WireGuard addr via [rendezvous](../rendezvous/README.md): default [boot](../rendezvous/boot.md) (repo Grok env; agent fallback), `tailcat` (agent), `ntfy` (random topic), `gitref` (hidden ref, private GitHub repo; preflight checks visibility on all profiles), `tailnet` (`TS_AUTHKEY` Grok dashboard secret). No secrets in `--message` (prompt text).

## If SSH setup stops

Pre-addr error: prints provider status + elapsed wait; empty conversation vs failed lookup give distinct diagnostics (neither proves provider timeout).

Pre-addr/pre-workload decline: prints reply, releases, retries same prompt on new agent (<=3 agents within startup limit, no retry >10m after first, never re-asks declining agent). `shell` has no workload wait -> [post-SSH refusal](../rendezvous/boot.md#if-the-agent-declines) warns only. `--message`: first refusal ends launch (agent may have acted). Recognizes `DECLINED` + [refusal wording](../labs/grok-hold-prompt.md#how-agents-refuse) (e.g. "I will not run that bootstrap") unless reporting failure; ending turn without setup = decline; setup failure != decline. Own server: [SSH](ssh.md) (`sortie doctor --backend=ssh --host=user@worker --profile=shell`).

`429` start-rate limit: retries <=4x after 2, 4, 8, 16s (or longer if requested); skips possibly-accepted requests and plan running-agent cap.

`warning: Grok reports:` = from Grok. `No usable build for your environment, so this agent started on the default image without its setup.` = SSH works, `install` setup missing (needs a finished env build, ~3m after a change).

## Keep a detached VM reachable

Foreground `sortie keepalive` on online host (multiple IDs/names; Ctrl-C pre-`rm`):

```sh
sortie keepalive --interval 10m desk
```

Follows update stream to reopen ended turns (~10s, exp backoff on rapid turn-ends); polls `--interval` if stream drops. Uses `composer-2.5` + single-command hold loop; if an agent declines, or repeatedly fails to hold, switches that session to zero-token 5m `/proc/uptime` reads.

`--no-turn`: skips turns, reads `/proc/uptime` every 5m; `--pause` (or `sortie pause desk`) ends active turns, sets `no_hold`. New launches: `--no-hold`, `SORTIE_NO_HOLD=1`, or `no_hold: true` (`config.yaml`/`sortie.yaml`; `--hold` overrides). **Warning:** `--no-turn` holds VM only while `keepalive` runs on online host (printed at startup); without reads, Grok suspends idle VMs after ~15m (~10m post-read) despite background procs. [Tests](../labs/grok-sidebar-api.md#idle-vm): 5m/10m reads held 4h (longest tried); default hold needs no host proc.

`inspect`: no resume. `status`: resumes idle hold agent or zero-token wakes `no_hold` VM. `pause`/`resume`: switch modes. `--keep`: prevents release on workload exit only. Alt loop:

```sh
scripts/grok-keepalive.sh ID
```

Polls `sortie status` every 600s (`SORTIE_KEEPALIVE_SECONDS`), inside 12-15m idle suspension ([re-measured](../labs/grok-sidebar-api.md#idle-vm): ~15m; follow-up restores SSH in ~2-3m).

Auth: 60-day `cursor::session` JWT in `~/.grok/auth.json` read per RPC (no refresh); 401 -> `grok login`.

Direct follow-up: `POST https://api2.cursor.sh/aiserver.v1.BackgroundComposerService/AddAsyncFollowupBackgroundComposer`, `Authorization: Bearer <token>`, `{"bcId":AGENT,"followup":"Keepalive. Reply ok and end your turn."}` (5-10m keeps SSH up; 30m hibernated). VM proc-line tokens (`--trace-auth-token` OIDC JWT `aud: https://cursor.com`, `--auth-token`/`--pty-auth-token` local daemon) cannot call composer API, though any VM proc can read them ([lab](../labs/grok-token-usage.md)).

### Keepalive service

A background service of your account replaces a hand-started `keepalive --no-turn`:

```sh
sortie service install                     # every saved --no-hold session
sortie service install --interval 3m web   # only these IDs or names
sortie service install --git-login         # also renew expired GitHub logins
sortie service status
sortie service uninstall
```

| System | Service | Runs | Log |
|---|---|---|---|
| Linux | systemd user unit `sortie-keepalive.service` | from login to logout; from boot on with `loginctl enable-linger "$USER"` | `journalctl --user -u sortie-keepalive.service` |
| macOS | launchd agent `com.maci0.sortie.keepalive` | while you are logged in to the desktop | `~/Library/Logs/sortie-keepalive.log` |
| Windows | scheduled task `sortie-keepalive`, no administrator needed | while you are logged on | `keepalive.log` in the state directory |

- `install` registers and starts the service. Run it again to change the sessions, the interval (default 5m) or `--git-login` (omitted values return to their defaults), or after an update: the running service keeps the old version until then. Windows locks the running executable, so run `uninstall` before you replace it.
- Without IDs, it reads the session store at every poll, so it picks up new `--no-hold` launches and drops removed sessions. It also covers paused sessions, since `pause` sets `no_hold`, and wakes VMs that Grok had already suspended. To let a VM suspend, name the sessions to cover, or `rm` it.
- With IDs or names, it covers exactly those, also hold sessions. A name follows a replacement that reuses it.
- The host must stay online. A service that ends by itself is restarted within about a minute. A failed poll is logged once and retried at the next one.
- It does not see variables exported only in a shell, such as `HTTPS_PROXY`. On Linux and macOS it records `XDG_STATE_HOME`; on Windows `install` refuses while that is set.
- `sortie service run` polls in the foreground.

## GitHub login

Grok writes a GitHub App token for the repo to the VM's `~/.gitconfig` (`insteadOf`) and `~/.config/gh/hosts.yml`. GitHub refuses it after about an hour, and Grok replaces an expired one only when an agent turn starts. A VM kept awake without turns (`--no-hold`, `pause`, `keepalive --no-turn`) therefore loses HTTPS `git`/`gh` access. Profiles with a deploy key push without this login.

```sh
sortie git-login desk
sortie exec --git-login desk -- git ls-remote https://github.com/OWNER/REPO HEAD
sortie git-login $(sortie ps -q -f backend=grok)
```

`git-login` runs `git ls-remote` and a `git push --dry-run` on the VM. The push changes nothing and is there because git reads a public repo without the login. `valid`: GitHub accepted the login (one that may only read counts), no turn. If GitHub refuses it, Sortie starts a short turn, repeats the check every second for up to a minute, ends the turn, and prints `renewed` or fails. The token goes from Grok to the VM; Sortie neither reads nor prints it. `exec --git-login` does the same before the command and does not run the command without a working login. An agent in a turn is refused, since ending the turn could stop its work: `sortie pause` first, or `pause` then `resume` for a VM that holds. While another `git-login` renews the same VM, try again in a minute instead: a pause would cut off its turn. If the turn ends by itself and `keepalive` or `resume` starts another, `git-login` leaves that one running.

To renew without asking each time, add `--git-login` to the process that keeps the VMs awake:

```sh
sortie service install --git-login
sortie keepalive --no-turn --git-login desk
```

After each wake it checks the login as `git-login` does and renews an expired one. Grok does not replace a login before it expires, so access can be missing until the next poll; a shorter `--interval` shortens that. Waking goes first: a poll spends at most half its interval on logins and leaves the rest to the next. After a turn for the login, whether it helped or not, the VM gets no other for 50 minutes, so a login that stays refused does not cost a turn per poll. That is remembered only while the process runs. Off by default, because it starts about one turn per VM and hour.

Cost: [measurements](../labs/grok-sidebar-api.md#github-login).

## Release and recovery

`sortie rm` releases VM + permanently deletes conversation; cloud shells need `--force` (`sortie cp`, `rm --dry-run desk`, `rm --force desk`). Agent ID saved pre-request so `rm --force ID` cleans interrupted launches. Lost record: `sortie recover --scan` lists untracked Sortie-named agents. Expired auth: `grok login`.

Pre-install honors `.bun-version` (Bun), `.nvmrc`/`.node-version` (Node): `X.Y.Z`, ranges (`1.2`, `^1.2.3`), Node LTS (`lts/*`): keeps matching installed or installs newest match ([pins](../profiles/gauntlet.md)).

Writes repo personal env (`SetPersonalEnvironmentJson`): `install` caching pinned tailcat/Tailscale tarballs + `toolchains.sh` for Builds snapshots, [boot](../rendezvous/boot.md) terminal, `start` if absent. Launch sends SSH bootstrap in initial prompt; Grok may boot older snapshot. Runtime secrets = transcript-redacted VM env vars (sortie never sets them); dashboard/secrets CRUD: [dashboard API](../labs/grok-dashboard-api.md). Live status, failed-launch boot events, 3 VM file reads + 1 write w/o SSH: [sidebar/machine API](../labs/grok-sidebar-api.md) (undocumented, all have fallbacks).

## Token usage

`sortie usage [--watch] [ID | --all]` tracks tokens, cache, launch vs follow-up overhead. `CURSOR_API_KEY` ([API Keys](https://grok.com/dashboard/api-keys)) -> exact Cloud Agents API (`source=api`); unset -> lower-bound from `GetBackgroundComposerConversation` via local login (`source=conversation`). `--watch`: wake-up deltas; `rm` saves final reading to `sortie history ID`.

Measured lower bounds (`o200k_base`, [lab](../labs/grok-token-usage.md#new-prompt-and-composer-25-2026-12-26)):
- Default hold (`composer-2.5`, no external keepalive): ~273-294 tokens at launch on `boot` (1 step, 79 input tokens waiting `/tmp/tc.log` + hold; unbuilt snapshot falls back to full bootstrap; ~99.5% < 0.36.0's ~60k), 0 tokens/h holding.
- `keepalive --no-turn` (`--no-hold`/`pause`): 0 steps if `boot` finishes pre-pause (~75 tokens if agent finishes first), 0 tokens/h while `sortie` runs.

[Capacity](../labs/vm-benchmarks.md) · [Keepalive svc](../labs/grok-tailscale-kubernetes.md#keep-grok-sessions-active)
