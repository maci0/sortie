# Grok cloud VM

![Sortie requests a VM. The cloud agent starts tailcat and publishes its address through rendezvous. Sortie waits for the address and connects over WireGuard.](../assets/diagrams/backend-grok.svg)

```sh
grok login
sortie doctor --backend=grok --profile=shell
sortie run --backend=grok --name desk -d shell
sortie inspect desk
sortie ssh desk
```

Use a clean, pushed GitHub branch and an unencrypted SSH file key. Sortie uses your local Grok login to start a Cloud Agent for the repo and branch. The VM starts tailcat with the launcher's public key and reports its WireGuard address to the launcher. By default the repository's Grok environment starts it [at boot](../rendezvous/boot.md), and the agent does if that fails. `--rendezvous=tailcat` leaves it to the agent. The address can also go through a random ntfy topic (`--rendezvous=ntfy`), a hidden ref in your private GitHub repository (`--rendezvous=gitref`) or your tailnet (`--rendezvous=tailnet`, needs a `TS_AUTHKEY` runtime secret in the Grok dashboard). See [rendezvous](../rendezvous/README.md). Git ref preflight checks the repository’s visibility for every profile. Sortie reads the address and connects over SSH. Keep secrets out of `--message`, which Grok receives as prompt text.

## If SSH setup stops

If Grok reports an error before publishing the address, Sortie shows the provider status and elapsed wait. An empty conversation and a failed conversation lookup produce different diagnostics. Neither establishes a provider timeout.

If the agent declines SSH or the session wait before the address arrives, Sortie prints its reply, releases it and sends the same prompt to a new agent, up to three agents within the startup limit. With SSH started at boot, the address usually arrives first, and a later refusal [only shows as a warning](../rendezvous/boot.md#if-the-agent-declines). It starts none later than 10 minutes after the first. It does not ask the agent that declined again. With `--message` the first refusal ends the launch, since the agent may already have carried out the message. Sortie recognizes the word `DECLINED` and [refusals in other words](../labs/grok-hold-prompt.md#how-agents-refuse), such as "I will not run that bootstrap", unless the reply reports a failure. An agent that ends its turn without having run the setup counts as declining too, whatever it says. One that ran it and failed does not. To use a server you control, follow the [direct SSH guide](ssh.md) and check it first, for example with `sortie doctor --backend=ssh --host=user@worker --profile=shell`.

## Keep a detached VM reachable

Use the built-in foreground command on a host that stays online. It accepts multiple IDs or names. Stop it with Ctrl-C before removal.

```sh
sortie keepalive --interval 10m desk
```

It follows Grok's update stream and reopens an ended turn within about 10 seconds, at most once a minute per agent. It also checks every session at each interval, so it goes on without the stream.

Use `sortie inspect desk` to check without resuming, `sortie status desk` to allow a resume, or `sortie resume desk` for an explicit request. `--keep` affects release when a workload exits; it cannot keep a sleeping host connected. The repository also includes a polling script (replace ID with the printed session ID):

```sh
scripts/grok-keepalive.sh ID
```

It calls `sortie status` every 600 seconds by default (`SORTIE_KEEPALIVE_SECONDS` changes it). Sortie can reopen a finished turn while the VM is needed. The agent holds its own turn with one command that polls for release every 30 seconds; the poll catches a turn that ended early. In an experiment a managed VM lost SSH 12-15 minutes after its composer went idle and a follow-up restored it about 2-3 minutes later, so 600 s stays under the idle window.

Sortie's login is the `cursor::session` token in `~/.grok/auth.json`, a 60-day JWT it reads on every RPC and never refreshes; that lifetime needs no refresh code for normal use. After it expires, `sortie status` and `sortie run` fail with 401 until the `grok`/`cursor-agent` CLI refreshes the file or `grok login` runs.

A host-side keepalive can also be deterministic: `POST https://api2.cursor.sh/aiserver.v1.BackgroundComposerService/AddAsyncFollowupBackgroundComposer` with `Authorization: Bearer` set to that token and `{"bcId":AGENT,"followup":"Keepalive. Reply ok and end your turn."}`. It starts a turn and refreshes the idle timer; the agent may re-enter its release-polling hold. Poking every 30 minutes left a hibernation gap; 5-10 minutes keeps SSH reachable. The tokens on a running VM's process lines are not composer logins and do not reach the API: `--trace-auth-token` is a user OIDC JWT scoped to the website (`aud: https://cursor.com`), and `--auth-token`/`--pty-auth-token` are local-daemon credentials. Any process on the VM can read them, so treat the VM as holding a website-scoped user token ([token usage lab](../labs/grok-token-usage.md)).

## Release and recovery

Explicit `sortie rm` releases the VM and permanently deletes its conversation; cloud shell removal needs `--force`. Save files with `sortie cp` first and preview the target with `sortie rm --dry-run desk`. After confirming the shell VM can be destroyed, run `sortie rm --force desk`. Sortie saves the agent ID before it requests the VM, so `sortie rm --force ID` also releases the VM of an interrupted launch. If the session record is lost, `sortie recover --scan` lists untracked agents that Sortie had named. Reauthenticate with `grok login` if the login expires.

Before installing locked dependencies, cloud setup honors the Bun version in `.bun-version` and the Node version in `.nvmrc` or `.node-version`: an exact `X.Y.Z`, a range such as `1.2` or `^1.2.3` or, for Node, an LTS line such as `lts/*`. It keeps an installed version that meets the pin, else installs the newest release that does. [All accepted pins](../profiles/gauntlet.md).

Sortie writes the repo's personal environment (`SetPersonalEnvironmentJson`): an `install` command that caches the pinned tailcat and Tailscale tarballs and runs `toolchains.sh`, so Builds snapshot them. The default [boot rendezvous](../rendezvous/boot.md) adds a terminal and, if there is none, a `start` command. Each launch sends its SSH bootstrap in the initial prompt. Grok can boot a snapshot built before the latest environment change. Grok runtime secrets reach the VM as environment variables, redacted from the transcript; sortie does not set them. The dashboard's other calls, including secrets CRUD, are mapped in the [dashboard API lab](../labs/grok-dashboard-api.md). Sortie also follows live agent status and reads two files on the VM and writes one without SSH ([sidebar and machine API lab](../labs/grok-sidebar-api.md)). Those routes are undocumented too, and each has a fallback.

## Token usage

`sortie usage [--watch] [ID | --all]` reads an agent's token and cache counters from the Cloud Agents API. It needs a user API key from [API Keys](https://grok.com/dashboard/api-keys) in `CURSOR_API_KEY`; the Grok login and tokens on the VM are rejected. `--watch` prints the difference between readings to show whether a wake-up hit the cache. `rm` saves a last reading before it deletes the conversation, and `sortie history ID` keeps it ([lab](../labs/grok-token-usage.md)).

[Observed capacity](../labs/vm-benchmarks.md) · [Keepalive service](../labs/grok-tailscale-kubernetes.md#keep-grok-sessions-active)
