# Architecture

Sortie ships one Go binary. Backends establish SSH access. Upload, setup, attach, logs, pull and rm share SSH code.

![The CLI manages session JSON, Git and backend selection. Grok and Antigravity report a Tailcat address through rendezvous. The external sortie-provider-NAME executable reports the address and optional host key on stdout. Profiles run over Tailcat SSH on cloud VMs or TCP SSH on your server or a provider machine.](../assets/diagrams/architecture.svg)

## Packages

| Package | Owns |
|---|---|
| `cmd/sortie` | `main`; version from `-ldflags "-X main.version=..."`, else embedded module version (`go install ...@vX.Y.Z`, README Install), else `dev` |
| `cmd/sortie-agent` | opt-in zero-dependency SSH-stdio guest helper and resident daemon (`--stdio`, `--daemon`, `--proxy`, `--version`), disabled unless `SORTIE_AGENT` (and `SORTIE_AGENT_DAEMON=1` for daemon mode) is set |
| `internal/agent` | NDJSON RPC protocol, client, server, and stdlib-only handlers (`ping`, `stats` with optional `nvidia-smi`, `inventory`, `machine`, `run_state`, `health`, `sync_inspect`) |
| `internal/cli` | command dispatch, `run` flags, launch rollback; `addCommand` (`commands.go`) registers dispatch, help, schema together; `output.go` (JSON output/errors), `schema.go` (clispec) |
| `internal/backend` | `Backend` interface/registry (`grok`, `agy`, `provider`, `runpod`, `ssh`), cloud prompt, and RunPod GPU catalog/value ranker (`runpod.go`, `runpod_gpus.go`, `gpu_specs.go`); above `vm`/`session`/`ntfy`, below `cli` |
| `internal/vm` | SSH client: tailcat (cloud) or TCP (`known_hosts` or `provider`/`runpod` pinned `HostKey`), keepalive, uploads, reconnecting PTY attach, `Stream`, `OpenStdio`, and Unix `sortie mux` pool daemon/client; takes `Conn` projection (transport/ID/addr/user/host_key), never imports `session` |
| `internal/remote` | embedded remote scripts (`setup.sh`, `run.sh`, `toolchains.sh`, `launch.sh`, `profile_*`) and per-session `vars` |
| `internal/github` | REST API: latest release, verified downloads, deploy keys |
| `internal/gitrepo` | local repo checks, GitHub remote parsing, `RepoOfDir`, `GitCtx`, `SafeConfigArgs` pins, `GIT_CONFIG_*` strip |
| `internal/httpguard` | shared `CheckRedirect` (same host, no https→http downgrade) for GitHub API, grok RPC, RunPod API, ntfy poll |
| `internal/ntfy` | ntfy topic polling; shared `AddressIn` parser and `WaitWith` wait loop used by all rendezvous |
| `internal/session` | one JSON file/session in `$XDG_STATE_HOME/sortie` (`~/.local/state/sortie` default); `KnownBackend` shared with `backend.Register`; delegates branch/topic validation to `gitrepo.ValidBranch`/`ntfy.ValidTopic`; `Resolve` restore fallback uses `gitrepo.RepoOfDir` |
| `internal/execctx` | `exec.CommandContext` with Unix process-group cancellation (plain on Windows) for `git`/`gh`, `agy` tmux, external providers (prevents grandchild pipe leaks) |
| `internal/retry` | exponential backoff and permanent errors |
| `internal/stall` | aborts stalled (never merely slow) transfers for SSH uploads, `pull`, release downloads |
| `internal/version` | release-tag parse/order (`Parse`/`Compare`/`CompareTags`) shared by self-update and cache pruning |
| `internal/textbound` | rune-safe untrusted error truncation, `DisplayPath`, `RedactFSErr`, `HomeDir`, `SyncDir` (shared durable-publish fsync), `HasControl` (control/invisible-format rule for shell-bound fields) + `HasVariationSelector` (blocks emoji selectors for login/agent/provider handle), `ReadCappedFile` |
| `internal/sshtest` | in-process test SSH server |
| `internal/libvirt` | hand-written libvirt RPC subset for `virt-manager`/`virsh` (list, describe, graphs, console, VNC, screenshot, and lifecycle actions; Go client libs lack server side); fed by `internal/cli/libvirt.go`, session-unaware |
| `internal/vnc` | VNC accelerator for `internal/cli/libvirt.go`: requests JPEG/continuous updates/fences, decodes Tight/ZRLE/raw into a persistent screen (even without a viewer), and sends raw pixel diffs |
| `internal/echo` | predictive local echo for distant consoles (`internal/cli/libvirt_ready.go`), correcting mismatches on echo |
| `internal/held` | keeps the output of a shell that waits for its user |
| `internal/deadnet` | stalled HTTP connection test helper |
| `internal/tools` | `tools`-tagged pin for `govulncheck` (`golang.org/x/vuln`) in `go.mod` so `make vuln` runs a `go.sum`-verified binary; never compiled into shipped binaries |

## Dependencies

Direct requires in `go.mod` (default: no new deps; every addition/bump needs rationale here):

| Module | Why not stdlib | Surface |
|---|---|---|
| `github.com/tailscale/tailcat` | WireGuard-tunnel SSH client (`NewClient`/`Addr`/`DialTCPPort` in `internal/vm`); `ts_omit_*` tags (Makefile) strip unused `tailscale.com` features | compiled set, ~34 modules |
| `golang.org/x/crypto` | SSH client, handshake, `known_hosts`, agent (`internal/vm`, `internal/cli`), PQ-first KEX | `ssh`, `ssh/agent`, `ssh/knownhosts` |
| `golang.org/x/term` | Terminal raw mode/size for attach (`internal/vm`, `internal/cli`) | small |
| `golang.org/x/text` | NFC normalization (paths, Antigravity trust, deploy-key titles) and full case folding (backend names) | `unicode/norm`, `cases` |
| `golang.org/x/net` | IDNA/punycode for ssh host validation (`idna.Lookup` in `internal/backend/ssh.go`) | `idna` only |
| `golang.org/x/vuln` | Tool-only pinned `govulncheck` (`internal/tools`); nightly `make vuln` | not compiled |
| `gopkg.in/yaml.v3` | Typed YAML decode for Compose manifests and backend contexts | `internal/cli/fleet.go`, `internal/cli/config.go` |
| `golang.org/x/sys` | Windows only: dir sync (`internal/textbound/syncdir_windows.go`), store/journal locks (`internal/session/lock_windows.go`, `internal/cli/journal_windows.go`), private `diagnose` file creation, `attach` console mode (`internal/vm/winch_windows.go`) | `windows` only (windows/amd64); one Linux test uses `unix` |

Supply chain: exact pins in `go.mod`, hashes verified against `sum.golang.org` in committed `go.sum`. Makefile pins `GOPROXY`/`GOSUMDB`, clears `GOPRIVATE`/`GONOPROXY`/`GONOSUMDB`, re-derives `GOMODCACHE` (ambient pre-seeded caches are trusted without re-hashing), and enforces `-mod=readonly`/`GOWORK=off`. Dependabot updates `gomod` and `github-actions` weekly (`.github/dependabot.yml`). Workflows pin actions by full SHA except the SLSA provenance reusable workflow (`v2.1.0` tag; full SHA in comment; generator self-verifies and rejects SHA pins). Releases ship CycloneDX SBOM and `THIRD-PARTY-LICENSES.txt` (`scripts/make-sbom.py`: union of `go list -deps` across release targets + `go.sum` hashes; fails on unclassified license or missing hash), `checksums.txt` covering binaries, SBOM, `LICENSE`, and `THIRD-PARTY-LICENSES.txt` (verified via `sha256sum -c` before publish), and SLSA provenance for every other asset (including `checksums.txt`). `update` checks SHA-256 only, not provenance. Full `go list -m all` (~670 modules) is mostly unshipped `tailscale.com` test/tool deps; SBOM covers only the compiled set.

Pins to watch: `tailscale.com` pre-release (`v1.105.0-pre.…`) is exact-required by `tailcat v0.8.0` (bump only together). Remote tailcat binary (`internal/backend/cloud.go`) is version- and SHA-256-pinned and verified on the VM before execution.

## Adding a backend

Implement `Backend` in `internal/backend/NAME.go`, register via `init` → `Register("NAME", factory)` (receives `run` backend options including `host`), and add `"NAME"` to `knownBackends` in `internal/session` first (`Register` panics otherwise).

- `Provision`: set `s.Transport`, `s.Addr`, `s.User`; replay on a session already recording handle + address must be a no-op. Cloud backends set and `Env.Persist` `s.Topic` before launch (cleared once address arrives) so mid-provision reruns wait on the live topic. Set `s.Agent` before any fallible step so `Release` can clean up.
- `Cloud`: true for disposable machines whose agent watches `ReleaseFile` (`~/.sortie-release`, written by `run.sh`/`launch.sh` on exit unless `--keep`, or by `rm` wipe); `provisionCloud` handles prompt and address wait.
- `Workdir`: checkout path (`{id}`/`{repo}` substituted); default `remote.SessionDir + "/{repo}"` unless provider clones itself.
- `Status`: must stay fast (`status`/`ls` pass 1m `probeTimeout`; `ls` SSH dial uses 20s `versionProbeTimeout`; `provisionCloud` passes launch ctx; `rm` uses `Probe` under `probeTimeout`, not `Status`).
- Optional `Pause(ctx, s) error` (`grok`, `runpod`): ends Grok turns (zero-token keepalive) or stops a RunPod pod (`POST /v2/pods/{id}/action {"action":"stop"}`), closing its local budget interval.
- Optional `Resume(ctx, s) (bool, error)` (`grok`, `runpod`): on `grok`, reopens ended agent turns (called by `status` while a profile runs or for profile-less sessions, and once if run state is unreadable; `wait` per active poll and once after unreadable run state; interactive `attach`/`ssh` every 2m via `resumeWhile`; and `provisionCloud` once when a `Finished` agent stops before posting its address; reads `Status` before sending, again under the per-session trust lock to prevent duplicate follow-ups, and again after a lost response to adopt landed follow-ups). On `runpod`, starts a stopped pod (`{"action":"start"}`), refreshes dynamic direct TCP IP/port and `/exec`-pinned `host_key`, and reopens the budget interval.
- Optional `Usage(ctx, s) (Usage, error)` (`grok`, `runpod`): returns Grok token/cache overhead or RunPod billing/estimate USD spend, hourly rate, GPU/disk split, billed seconds, and account balance (`rm` records a final event before release).
- Optional `Prunable(ctx, s) (bool, error)` (only `grok`): `prune` forgets a session only when true (Grok archived/cancelled/expired, never paused: paused composers may hold files). Bounded by `probeTimeout` in `ls`'s `listProbes` pool; never contacts guest or releases.
- Tests inject clocks, sleeps, and ntfy entropy; production uses wall-clock time and `crypto/rand`.

## External providers

`provider` (`internal/backend/provider.go`) delegates lifecycle to `sortie-provider-<NAME>` on `PATH` (`--provider=NAME` or `SORTIE_PROVIDER`; `<NAME>` matches `^[a-z0-9][a-z0-9-]{0,62}$` to block path/flag injection).

- `provision`: stdin receives `{"protocol":1,"session_id":"...","pubkey":"...","options":{"k":["v"]}}` (`options` omitted if none); stdout emits NDJSON (≤64 KiB/line, ≤1 MiB total). Early `{"handle":"..."}` persists immediately to `s.Agent` for cancellation rollback; final object provides `handle`, `addr` (`host[:port]`), optional `user`, optional `host_key` (`"<type> <base64>"`). Sanitized stderr streams to progress. Replays are no-ops once handle + addr are saved; without addr, the plugin sees the same `session_id` and must return the existing machine.
- `status <handle>`: prints `{"status":"running|stopped|refused|finished|failed|unknown","detail":"..."}` (`detail` shown in `sortie status` only for `unknown`).
- `release <handle>`: idempotent deletion (exit 0 if already gone); aborts after 10m (2m on failed-launch rollback) and keeps the session for retry.

Uses `TransportSSH` (no tailcat/ntfy); pins reported `host_key` instead of `~/.ssh/known_hosts`. Before uploads/setup, `waitCloudInit` (`internal/cli/environment.go`) runs `cloud-init status --wait` if `/run/cloud-init/status.json` shows cloud-init started ([recipe](../backend/provider.md#cloud-init)).

## RunPod backend

`runpod` (`internal/backend/runpod.go`, `runpod_gpus.go`, `gpu_specs.go`) manages GPU pods over REST API v2 (`https://api.runpod.io/v2`) using `RUNPOD_API_KEY` (`Authorization: Bearer`, `httpguard.SameHost`, 8 MiB response cap, 30s timeout).

- `Provision`: resolves `--gpu=SPEC` (or `auto`, `best-value`, `cheapest`, `best-vram`) through `FetchRunPodGPUs` + `MatchRunPodGPU`, creates `sortie-<ID>` with `ports: ["22/tcp"]` and `env.PUBLIC_KEY` (`vm.UsablePubKey`), and persists pod ID (`s.Agent`), `s.GPU`, `s.GPUCount`, `s.Cloud`, and `s.CostPerHour` before polling so Ctrl-C rollback always deletes the pod. Once `RUNNING` with a direct TCP SSH endpoint, fetches `/etc/ssh/ssh_host_*_key.pub` via `POST /v2/pods/{id}/exec` over TLS and pins `s.HostKey` (`TransportSSH`, `Cloud() == false`, no rendezvous).
- `gpus` and ranker: `FetchRunPodGPUs` queries `/v2/catalog/gpus?include=AVAILABILITY&product=POD` (`runpod-v2`) when `RUNPOD_API_KEY` is set or falls back to unauthenticated `https://api.runpod.io/graphql` (`gpuTypes`, `runpod-graphql`). `RankGPUs` computes `VRAM/$`, dense FP16/BF16 `TFLOPS/$`, `GB/s/$`, and workload-weighted `value_score` (`balanced`, `llm`, `training`, `vram`).
- Lifecycle and billing: `Pause`/`Resume` call `/v2/pods/{id}/action` (`stop`/`start`, with resume refreshing IP/port and host key); `Release` calls `DELETE /v2/pods/{id}` (404 treated as gone); `Usage` reads `/v2/billing/pods` (`runpod-billing`) or falls back to uptime × rate (`runpod-estimate`) plus `/v2/billing/balance`; `RunPodSortiePods` paginates `GET /v2/pods` (up to 100 pages) for `doctor`. `budget` tracks UTC-day hours, `estimated_usd`, `burn_rate_usd_per_hour`, `by_backend`, and `--daily-usd` launch caps ([RunPod guide](../backend/runpod.md), [budgets](../fleet/budget.md)).

## Launch

![Sortie validates inputs, saves a session, prepares a managed Nomad leader or Gauntlet deploy key when needed, provisions the machine and connects over SSH. Shell, Gauntlet and script launches have distinct outcomes. Setup errors or cancellation trigger rollback.](../assets/diagrams/launch.svg)

For the k0s deployment, see the [worker architecture and network paths](../labs/grok-tailscale-kubernetes.md#architecture).

## Discovery and session control

[Backends](../backend/README.md) supply a direct SSH endpoint or wait on [rendezvous](../rendezvous/README.md). Cloud sessions record the channel (`recordedRendezvous`, `internal/cli/run.go`: default `boot` on Grok, `tailcat` on Antigravity; empty = `ntfy`). `tailcat`/`boot` open a local tailcat listener before sending the prompt and close it when the wait ends (`internal/backend/rendezvous_tailcat.go`). On Grok (any channel), launches also read the address from VM tailcat logs and follow live agent status via Grok's API (`internal/backend/grok_launch_watch.go`). `sortie recover ID` runs the same wait for interrupted launches (`recoverLaunch`, `internal/cli/history.go`). `gitref` verifies private GitHub visibility with a local token before provisioning any cloud profile; `tailnet` serves only the address via MagicDNS (SSH still uses tailcat).

Settings resolve per field: flags / Compose service → env → active context (`config.yaml` via `context use`) → YAML `defaults` → `grok`; existing sessions use recorded state ([contexts](../setup/README.md)). `config validate`/`view` read local settings; `compose config` previews without provisioning ([local config](../setup/README.md#local-configuration-commands), [examples](../../examples/README.md)).

Fleet commands resolve names to numeric IDs; event journals record local observations; Compose labels group by manifest path + service; collection receipts gate teardown ([fleet](../fleet/README.md), [reconcile](../fleet/reconcile.md)). `health` probes processes, containers, loopback listeners, or exit codes over SSH; [doctor/cache](../setup/diagnostics.md) check prerequisites and cached binaries.

## Detached workload supervision

On Unix, `-d` with `--ttl`, `--timeout`, `--publish`, or `--supervise` starts a local monitor storing plans in `<state>/supervisor/` (`sortie supervisor status|start`). TTL runs from launch (safe removal on exit/expiry); timeout runs from workload start (stops workload, retains session; a later TTL removes it; foreground runs hand post-timeout TTL to a Unix monitor unless downloads are pending). Published ports bind loopback over SSH. Deadlines/forwarding require the launcher online; `--rm` and `--download` require foreground runs.

## Managed Nomad

[Nomad](../profiles/nomad.md) without external servers defaults to a local single-server cluster: saves `nomad_ip`, serializes checksum-verified server startup, waits for a leader, and uploads `NOMAD_SERVERS` over SSH. A detached supervisor holds a lease until agent exit and rechecks saved workers, live clients, and unfinished jobs under the startup lock before idle shutdown (failed reads block shutdown). State lives in `<state>/nomad/`; HTTP/gossip bind loopback, RPC binds the trusted address. `nomad status|logs|stop`, `drain ID`, and [job/node commands](../nomad/README.md) (default namespace; node commands take Nomad node IDs) target this server; external servers and other profiles bypass it.

## On the machine

`~/.sortie/ID/` holds `vars`, `setup.sh`, `run.sh`, `toolchains.sh`, `bin/{gauntlet,microagent}` (+ `zig` symlink for Zig), `microagent.toml` (0600, `MICROAGENT_CONFIG`), optional `deploy_key`, optional `env` (0600, exported by `run.sh`/`launch.sh`), `known_hosts` (github.com pinned), `run.log`, and `exit-code`. Checkouts use `deploy_key` via `core.sshCommand` under alias `sortie-github` (bypassing cloud VM URL rewrites) and set `commit.gpgsign`/`tag.gpgsign` false (overriding provider signing). `rm` saves logs, checks unpushed work, and deletes the dir.

Script profiles (all except `gauntlet`/`shell`) upload `vars`, `launch.sh`, `profile` (embedded `internal/remote/profile_NAME.*` or custom script via `#!`; `geekbench` uploads `profile_bench.py` run with `--geekbench-only`), and optional `env` (0600, parsed by `parseEnvFile`, checked by `checkProfileEnv`). `launch.sh` runs in tmux `sortie-ID`, exporting `env` in a subshell (or `docker run --env-file` for `--image`), teeing to `run.log`, and writing `exit-code`. No checkout → `rm` skips unpushed-work checks.

Remote commands run in the user's login shell (may be zsh): quote zsh-expanded tokens like leading-`=` tmux targets.

[Paseo Bun](../profiles/paseo.md) resolves latest stable maci0/paseo-bun at each start, verifies checksum, reuses version+digest cache, and runs foreground with relay disabled (`sortie port` for access).

## Cloud agents

Grok launches via `~/.grok/auth.json` and one Connect protobuf start RPC for the selected GitHub repo/branch.

Because Grok boots the active snapshot (which may predate a `SetPersonalEnvironmentJson` update), every prompt includes its own tailcat bootstrap (serialized by file lock). A sole launch retries once (without repeating `--message`) if the agent ends empty or `FAILED` before posting an address. On refusal — by wording (`refusedLaunch`, `internal/backend/refusal.go`) or ending without creating the bootstrap lock file (`setupNeverRan`, `internal/backend/grok_machine.go`) — `bringUp` (`internal/cli/run.go`) releases it and launches a fresh agent (new topic/rendezvous), up to `launchAgents` (3), never after `DeclineWindow` (10m) or with `--message`; release failure triggers rollback without retrying. The same happens to an agent that ends its turn without holding a VM that SSH already reaches: before a profile or `--setup` script starts, `awaitHold` looks for `~/.sortie-holding`, which the wait command creates first, and asks Grok for the agent's status, for up to `holdWait` (3 min). A start answered with `429` created no agent, so the same request is repeated (`rateLimitedStart`, `internal/backend/grok_launch.go`).

Under a per-repo lock, `prepareGrokEnv` strips legacy `sortie-tailcat` terminals and `true # sortie` markers. Default `boot` keeps one `sortie-tailcat-HASH` terminal per SSH key + bootstrap version (seed + date; pruned after 90 days unrenewed or by `system prune-boot`; no per-launch command in `internal/backend/grok_boot.go`, keeping old snapshots usable; missing terminals fall back to agent SSH; [boot](../rendezvous/boot.md)). Only a sole pending launch (`cli.soleLaunch`) refreshes missing/Sortie-managed `install` commands (prefetching pinned tailcat/Tailscale tarballs to `~/.cache/sortie` and running base64 `toolchains.sh`, marked `# sortie toolchains`; bootstrap SHA-256-verifies cached and fetched tarballs). User commands and other terminals survive; explicit empty terminal list clears stale entries.

Grok acknowledges but skips identical environment writes (including `{}`), so each write appends a whitespace nonce (process counter + random bytes, immune to clock steps). Sortie verifies via `sameJSON` (`internal/backend/grokenv.go`) and skips resending equal values.

The prompt instructs the agent to fetch pinned SHA-256-verified tailcat, serve key-only SSH from a `genkey --fixed-region` key under a restart loop (preserving address across crashes), report `tailcat=<address>` via `backend.Rendezvous` (8 tries with backoff), execute any validated `--message` (`backend.ValidateMessage`), and wait for RELEASE (`~/.sortie-release` or `orphanAfter` 20m without connection). Prompt explains purpose and, on Grok, where to verify requester identity ([measured wording](../labs/grok-hold-prompt.md)). Agents install nothing: on cloud VMs `run.sh` runs `toolchains.sh` (`.sortie/install.sh` if present, else checksum-verified Go/uv+`uv sync --frozen`/Node/bun/rustup/shellcheck, adding `~/.local/bin` and `~/.cargo/bin` to `~/.profile`; failures report and proceed) and sources `~/.profile`. Hold command creates `~/.sortie-holding` and polls every 30s on Grok (one command) and 540s per turn on Antigravity. Tailcat address is the WireGuard server key, so SSH host key is not rechecked.
