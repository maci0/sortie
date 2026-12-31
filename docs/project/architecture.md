# Architecture

1 Go binary; backends establish SSH; upload/setup/attach/logs/pull/rm share SSH.

![CLI manages session JSON, Git, and backends; cloud backends report Tailcat addresses via rendezvous and sortie-provider-NAME prints address/host key on stdout; profiles run over Tailcat or TCP SSH.](../assets/diagrams/architecture.svg)

## Packages

| Package | Owns |
|---|---|
| `cmd/sortie` | `main`; version: `-ldflags "-X main.version=..."` → embedded module (`go install ...@vX.Y.Z`, README Install) → `dev` |
| `cmd/sortie-agent` | opt-in 0-dep SSH-stdio helper/daemon (`--stdio`/`--daemon`/`--proxy`/`--version`); off unless `SORTIE_AGENT` (+`SORTIE_AGENT_DAEMON=1`) |
| `internal/agent` | NDJSON RPC protocol/client/server; stdlib handlers: `ping`, `stats` (+`nvidia-smi`), `inventory`, `machine`, `run_state`, `health`, `sync_inspect` |
| `internal/cli` | dispatch, `run` flags, rollback; `addCommand` (`commands.go`) registers dispatch/help/schema; `output.go` (JSON/errors), `schema.go` (clispec) |
| `internal/backend` | `Backend` interface/registry (`grok`/`agy`/`provider`/`runpod`/`ssh`), cloud prompt, RunPod catalog/ranker (`runpod.go`, `runpod_gpus.go`, `gpu_specs.go`); above `vm`/`session`/`ntfy`, below `cli` |
| `internal/vm` | SSH client: tailcat (cloud) or TCP (`known_hosts` or `provider`/`runpod` pinned `HostKey`), keepalive, uploads, reconnecting PTY attach, `Stream`, `OpenStdio`, Unix `sortie mux` pool; takes `Conn` (transport/ID/addr/user/host_key), never imports `session` |
| `internal/remote` | embedded scripts (`setup.sh`, `run.sh`, `toolchains.sh`, `launch.sh`, `profile_*`), per-session `vars` |
| `internal/github` | REST: latest release, verified downloads, deploy keys |
| `internal/gitrepo` | repo checks, GitHub remote parse, `RepoOfDir`, `GitCtx`, `SafeConfigArgs`, `GIT_CONFIG_*` strip |
| `internal/httpguard` | `CheckRedirect` (same host, no https→http) for GitHub/grok/RunPod/ntfy |
| `internal/ntfy` | ntfy poll; `AddressIn` + `WaitWith` for all rendezvous |
| `internal/session` | JSON/session in `$XDG_STATE_HOME/sortie` (`~/.local/state/sortie`); `KnownBackend` w/ `backend.Register`; validates via `gitrepo.ValidBranch`/`ntfy.ValidTopic`; `Resolve` fallback `gitrepo.RepoOfDir` |
| `internal/execctx` | `exec.CommandContext` + Unix pgrp cancel (plain Windows) for `git`/`gh`, `agy` tmux, providers (no grandchild pipe leaks) |
| `internal/retry` | exp backoff, permanent errors |
| `internal/stall` | aborts stalled (not slow) SSH uploads, `pull`, release downloads |
| `internal/version` | tag parse/order (`Parse`/`Compare`/`CompareTags`) for self-update/cache prune |
| `internal/textbound` | rune-safe truncation, `DisplayPath`, `RedactFSErr`, `HomeDir`, `SyncDir` (fsync), `HasControl` (control/invisible-format, shell-bound) + `HasVariationSelector` (blocks emoji selectors: login/agent/provider handle), `ReadCappedFile` |
| `internal/sshtest` | in-process test SSH server |
| `internal/libvirt` | hand-written libvirt RPC server subset (`virt-manager`/`virsh`: list/describe/graphs/console/VNC/screenshot/lifecycle; Go libs lack server); fed by `internal/cli/libvirt.go`, session-unaware |
| `internal/vnc` | VNC accelerator (`internal/cli/libvirt.go`): JPEG/continuous updates/fences, Tight/ZRLE/raw → persistent screen (even sans viewer), raw diffs |
| `internal/echo` | predictive local echo (`internal/cli/libvirt_ready.go`), corrects mismatches |
| `internal/held` | retains output of shell waiting for user |
| `internal/deadnet` | stalled HTTP test helper |
| `internal/tools` | `tools`-tagged `govulncheck` (`golang.org/x/vuln`) pin in `go.mod` for `go.sum`-verified `make vuln`; unshipped |

## Dependencies

Direct `go.mod` requires (default: no new deps; every addition/bump needs rationale here):

| Module | Why not stdlib | Surface |
|---|---|---|
| `github.com/tailscale/tailcat` | WireGuard SSH (`NewClient`/`Addr`/`DialTCPPort`, `internal/vm`); `ts_omit_*` tags strip unused `tailscale.com` | compiled, ~34 mods |
| `golang.org/x/crypto` | SSH/handshake/`known_hosts`/agent (`internal/vm`, `internal/cli`), PQ-first KEX | `ssh`, `ssh/agent`, `ssh/knownhosts` |
| `golang.org/x/term` | Raw mode/size for attach (`internal/vm`, `internal/cli`) | small |
| `golang.org/x/text` | NFC (paths, Agy trust, deploy-key titles), case folding (backends) | `unicode/norm`, `cases` |
| `golang.org/x/net` | IDNA/punycode SSH host check (`idna.Lookup`, `internal/backend/ssh.go`) | `idna` |
| `golang.org/x/vuln` | Tool-only `govulncheck` (`internal/tools`), nightly `make vuln` | unshipped |
| `gopkg.in/yaml.v3` | Typed YAML: Compose manifests, backend contexts | `internal/cli/fleet.go`, `config.go` |
| `golang.org/x/sys` | Windows: dir sync (`internal/textbound/syncdir_windows.go`), store/journal locks (`internal/session/lock_windows.go`, `internal/cli/journal_windows.go`), private `diagnose` file, `attach` console (`internal/vm/winch_windows.go`) | `windows/amd64` (+1 Linux `unix` test) |

Supply chain: exact `go.mod` pins, `sum.golang.org`-verified `go.sum`. Makefile pins `GOPROXY`/`GOSUMDB`, clears `GOPRIVATE`/`GONOPROXY`/`GONOSUMDB`, re-derives `GOMODCACHE` (ambient caches trusted unhashed), enforces `-mod=readonly`/`GOWORK=off`. Dependabot weekly `gomod`/`github-actions` (`.github/dependabot.yml`). Actions pinned by full SHA except SLSA reusable workflow (`v2.1.0` tag, SHA comment; self-verifies, rejects SHA pins). Releases ship CycloneDX SBOM + `THIRD-PARTY-LICENSES.txt` (`scripts/make-sbom.py`: union of `go list -deps` across release targets + `go.sum` hashes; fails on unclassified license/missing hash), `checksums.txt` (binaries/SBOM/`LICENSE`/`THIRD-PARTY-LICENSES.txt`, `sha256sum -c` pre-publish), SLSA provenance for every other asset incl. `checksums.txt`; `update` checks SHA-256 only. `go list -m all` (~670) is mostly unshipped `tailscale.com` test/tool deps; SBOM = compiled set.

Watch pins: `tailscale.com` `v1.105.0-pre.…` exact-required by `tailcat v0.8.0` (bump together); remote tailcat (`internal/backend/cloud.go`) version+SHA-256 pinned, verified on VM pre-exec.

## Adding a backend

Implement `Backend` (`internal/backend/NAME.go`), `init`→`Register("NAME", factory)` (gets `run` opts incl. `host`); add `"NAME"` to `knownBackends` (`internal/session`) first (else panic).

- `Provision`: set `s.Transport`/`s.Addr`/`s.User`; replay w/ handle+addr = no-op. Cloud sets+`Env.Persist` `s.Topic` pre-launch (cleared on addr) for mid-provision reruns; set `s.Agent` pre-fallible-step for `Release`.
- `Cloud`: true for disposable VMs watching `ReleaseFile` (`~/.sortie-release`, written by `run.sh`/`launch.sh` on exit unless `--keep`, or `rm` wipe); `provisionCloud` handles prompt+addr wait.
- `Workdir`: checkout path (`{id}`/`{repo}`); default `remote.SessionDir + "/{repo}"` unless provider clones.
- `Status`: fast (`status`/`ls` 1m `probeTimeout`; `ls` SSH dial 20s `versionProbeTimeout`; `provisionCloud` launch ctx; `rm` uses `Probe` under `probeTimeout`, not `Status`).
- Opt `Pause(ctx, s) error` (`grok`/`runpod`): ends Grok turns (0-token keepalive) or stops RunPod (`POST /v2/pods/{id}/action {"action":"stop"}`), closing local budget interval.
- Opt `RenewGitLogin(ctx, s) (end, error)` (`grok` only): starts the turn in which the provider replaces an expired GitHub login on the VM; `ensureGitLogin` (`internal/cli/git_login.go`) checks before and after, then calls `end`, which ends the turn unless Sortie has started a later one.
- Opt `Resume(ctx, s) (bool, error)` (`grok`/`runpod`): Grok reopens ended turns (`status` while running/profile-less + once if run state unreadable; `wait` per active poll + once post-unreadable; interactive `attach`/`ssh` every 2m via `resumeWhile`; `provisionCloud` once when `Finished` agent stops pre-addr; checks `Status` pre-send, again under per-session trust lock (no dupes), and again post-lost-response to adopt landed follow-ups). RunPod starts (`{"action":"start"}`), refreshes TCP IP/port + `/exec`-pinned `host_key`, reopens budget interval.
- Opt `Usage(ctx, s) (Usage, error)` (`grok`/`runpod`): Grok tokens/cache or RunPod billing/estimate USD, hourly rate, GPU/disk split, billed secs, balance (`rm` records final event pre-release).
- Opt `Prunable(ctx, s) (bool, error)` (`grok` only): `prune` forgets only if true (archived/cancelled/expired, never paused—may hold files); `probeTimeout` in `ls` `listProbes` pool; never contacts guest/releases.
- Tests inject clocks/sleeps/ntfy entropy; prod uses wall-clock + `crypto/rand`.

## External providers

`provider` (`internal/backend/provider.go`) → `sortie-provider-<NAME>` on `PATH` (`--provider=NAME`/`SORTIE_PROVIDER`; `^[a-z0-9][a-z0-9-]{0,62}$` blocks path/flag injection).

- `provision`: stdin `{"protocol":1,"session_id":"...","pubkey":"...","options":{"k":["v"]}}` (`options` omitted if none); stdout NDJSON (≤64 KiB/line, ≤1 MiB total). Early `{"handle":"..."}` persists to `s.Agent` for rollback; final object: `handle`, `addr` (`host[:port]`), opt `user`, opt `host_key` (`"<type> <base64>"`). Sanitized stderr → progress. Replay w/ handle+addr = no-op; sans addr, plugin sees same `session_id` and must return existing machine.
- `status <handle>`: `{"status":"running|stopped|refused|finished|failed|unknown","detail":"..."}` (`detail` shown in `sortie status` only for `unknown`).
- `release <handle>`: idempotent (exit 0 if gone); aborts 10m (2m rollback), keeps session for retry.

Uses `TransportSSH` (no tailcat/ntfy); pins `host_key` instead of `~/.ssh/known_hosts`. Pre-upload/setup `waitCloudInit` (`internal/cli/environment.go`) runs `cloud-init status --wait` if `/run/cloud-init/status.json` shows started ([recipe](../backend/provider.md#cloud-init)).

## RunPod backend

`runpod` (`internal/backend/runpod.go`, `runpod_gpus.go`, `gpu_specs.go`): REST v2 (`https://api.runpod.io/v2`), `RUNPOD_API_KEY` (`Authorization: Bearer`, `httpguard.SameHost`, 8 MiB cap, 30s timeout).

- `Provision`: `--gpu=SPEC`/`auto`/`best-value`/`cheapest`/`best-vram` via `FetchRunPodGPUs`+`MatchRunPodGPU`; creates `sortie-<ID>` (`ports: ["22/tcp"]`, `env.PUBLIC_KEY` from `vm.UsablePubKey`); persists `s.Agent`/`s.GPU`/`s.GPUCount`/`s.Cloud`/`s.CostPerHour` pre-poll for Ctrl-C rollback. Once `RUNNING` w/ direct TCP SSH, `POST /v2/pods/{id}/exec` over TLS reads `/etc/ssh/ssh_host_*_key.pub`, pins `s.HostKey` (`TransportSSH`, `Cloud() == false`, no rendezvous).
- `gpus`/ranker: `FetchRunPodGPUs` queries `/v2/catalog/gpus?include=AVAILABILITY&product=POD` (`runpod-v2`) w/ key else unauth `https://api.runpod.io/graphql` (`gpuTypes`, `runpod-graphql`). `RankGPUs` computes `VRAM/$`, dense FP16/BF16 `TFLOPS/$`, `GB/s/$`, workload-weighted `value_score` (`balanced`/`llm`/`training`/`vram`).
- Lifecycle/billing: `Pause`/`Resume` → `/v2/pods/{id}/action` (`stop`/`start`, resume refreshes IP/port+host key); `Release` → `DELETE /v2/pods/{id}` (404=gone); `Usage` → `/v2/billing/pods` (`runpod-billing`) else uptime×rate (`runpod-estimate`) + `/v2/billing/balance`; `RunPodSortiePods` paginates `GET /v2/pods` (≤100 pages) for `doctor`. `budget` tracks UTC-day hours, `estimated_usd`, `burn_rate_usd_per_hour`, `by_backend`, `--daily-usd` caps ([RunPod](../backend/runpod.md), [budgets](../fleet/budget.md)).

## Launch

![Sortie validates inputs, saves session, prepares Nomad leader or deploy key if needed, provisions and connects over SSH; shell/Gauntlet/script outcomes differ; errors or cancel trigger rollback.](../assets/diagrams/launch.svg)

k0s: [worker architecture & network paths](../labs/grok-tailscale-kubernetes.md#architecture).

## Discovery and session control

[Backends](../backend/README.md) supply direct SSH or wait on [rendezvous](../rendezvous/README.md). Cloud records channel (`recordedRendezvous`, `internal/cli/run.go`: default `boot` Grok, `tailcat` Agy, empty=`ntfy`). `tailcat`/`boot` open local listener pre-prompt, close post-wait (`internal/backend/rendezvous_tailcat.go`). Grok (any channel) also reads VM tailcat logs + live API status (`internal/backend/grok_launch_watch.go`). `sortie recover ID` (`recoverLaunch`, `internal/cli/history.go`) resumes interrupted waits. `gitref` needs a private GitHub repo for any cloud profile (checked w/ local token pre-provision); `tailnet` serves addr via MagicDNS only (SSH still tailcat).

Precedence: flags/Compose → env → active context (`config.yaml` via `context use`) → YAML `defaults` → `grok`; existing sessions use recorded state ([contexts](../setup/README.md)). `config validate`/`view` local; `compose config` previews sans provision ([local config](../setup/README.md#local-configuration-commands), [examples](../../examples/README.md)).

Fleet resolves names→IDs; event journals log local observations; Compose labels group by manifest path+service; collection receipts gate teardown ([fleet](../fleet/README.md), [reconcile](../fleet/reconcile.md)). `health` probes processes/containers/loopback/exit codes over SSH; [doctor/cache](../setup/diagnostics.md) check prereqs/cached binaries.

## Detached workload supervision

Unix `-d` w/ `--ttl`/`--timeout`/`--publish`/`--supervise` starts local monitor storing plans in `<state>/supervisor/` (`sortie supervisor status|start`). TTL from launch (safe removal on exit/expiry); timeout from workload start (stops workload, keeps session; later TTL removes; foreground hands post-timeout TTL to Unix monitor unless downloads pending). Published ports bind loopback over SSH. Deadlines/forwarding need launcher online; `--rm`/`--download` need foreground.

## Managed Nomad

[Nomad](../profiles/nomad.md) sans external servers → local single-server: saves `nomad_ip`, serializes checksum-verified startup, waits leader, SSH-uploads `NOMAD_SERVERS`. Detached supervisor holds lease until agent exit, rechecks saved workers/live clients/unfinished jobs under startup lock pre-idle-shutdown (failed reads block shutdown). State `<state>/nomad/`; HTTP/gossip loopback, RPC trusted addr. `nomad status|logs|stop`, `drain ID`, [job/node cmds](../nomad/README.md) (default ns; node cmds take Nomad node IDs) target it; external servers/other profiles bypass.

## On the machine

`~/.sortie/ID/`: `vars`, `setup.sh`, `run.sh`, `toolchains.sh`, `bin/{gauntlet,microagent}` (+`zig` symlink), `microagent.toml` (`0600`, `MICROAGENT_CONFIG`), opt `deploy_key`, opt `env` (`0600`, exported by `run.sh`/`launch.sh`), `known_hosts` (`github.com` pinned), `run.log`, `exit-code`. Checkouts use `deploy_key` via `core.sshCommand` alias `sortie-github` (bypassing VM URL rewrites), disable `commit.gpgsign`/`tag.gpgsign`. `rm` saves logs, checks unpushed work, deletes dir.

Script profiles (non-`gauntlet`/`shell`) upload `vars`, `launch.sh`, `profile` (embedded `internal/remote/profile_NAME.*` or `#!` custom; `geekbench` uploads `profile_bench.py` w/ `--geekbench-only`), opt `env` (`0600`, `parseEnvFile`/`checkProfileEnv`). `launch.sh` runs in tmux `sortie-ID`, exports `env` in subshell (or `docker run --env-file` for `--image`), tees `run.log`, writes `exit-code`; no checkout → `rm` skips unpushed check.

Remote cmds run in login shell (may be zsh): quote zsh-expanded tokens (e.g. leading `=` tmux targets).

[Paseo Bun](../profiles/paseo.md): resolves latest stable `maci0/paseo-bun` each start, verifies checksum, reuses version+digest cache, foreground w/ relay off (`sortie port`).

## Cloud agents

Grok launches via `~/.grok/auth.json` + 1 Connect protobuf start RPC for repo/branch.

Active snapshot may predate `SetPersonalEnvironmentJson` → every prompt embeds file-locked tailcat bootstrap. Sole launch retries once (no `--message` repeat) if agent ends empty/`FAILED` pre-addr. On refusal (`refusedLaunch`, `internal/backend/refusal.go`) or ending sans bootstrap lock (`setupNeverRan`, `internal/backend/grok_machine.go`), `bringUp` (`internal/cli/run.go`) releases & launches fresh agent (new topic/rendezvous) up to `launchAgents` (3), never after `DeclineWindow` (10m) or w/ `--message`; release error → rollback sans retry. Same if agent ends turn without holding SSH-reachable VM: pre-profile/`--setup`, `awaitHold` checks `~/.sortie-holding` (created first by wait cmd) + Grok status up to `holdWait` (3m). `429` start created no agent → repeat same request (`rateLimitedStart`, `internal/backend/grok_launch.go`).

Under per-repo lock, `prepareGrokEnv` strips legacy `sortie-tailcat` terminals + `true # sortie` markers. Default `boot` keeps 1 `sortie-tailcat-HASH` terminal per SSH key + bootstrap version (seed+date; pruned >90d unrenewed or `system prune-boot`; no per-launch cmd in `internal/backend/grok_boot.go` so old snapshots stay usable; missing falls back to agent SSH; [boot](../rendezvous/boot.md)). Only sole pending launch (`cli.soleLaunch`) refreshes missing/Sortie-managed `install` cmds (prefetches pinned tailcat/Tailscale tarballs to `~/.cache/sortie`, runs base64 `toolchains.sh` marked `# sortie toolchains`; bootstrap SHA-256-verifies cached+fetched tarballs). User cmds/other terminals survive; explicit empty terminal list clears stale entries.

Grok acks/skips identical env writes (incl. `{}`) → appends whitespace nonce (process counter + random bytes, clock-step-immune); `sameJSON` (`internal/backend/grokenv.go`) verifies & skips equal sends.

Prompt tells agent: fetch pinned SHA-256-verified tailcat, serve key-only SSH from `genkey --fixed-region` key in restart loop (preserves addr across crashes), report `tailcat=<address>` via `backend.Rendezvous` (8 tries w/ backoff), run validated `--message` (`backend.ValidateMessage`), wait for RELEASE (`~/.sortie-release` or `orphanAfter` 20m unconnected). Explains purpose + (Grok) requester verification ([measured wording](../labs/grok-hold-prompt.md)). Agents install nothing: cloud `run.sh` runs `toolchains.sh` (`.sortie/install.sh` else checksum-verified Go/uv+`uv sync --frozen`/Node/bun/rustup/shellcheck, adding `~/.local/bin`+`~/.cargo/bin` to `~/.profile`; failures report & proceed) and sources `~/.profile`. Hold cmd creates `~/.sortie-holding`, polls 30s Grok (1 cmd) / 540s per turn Agy. Tailcat addr = WireGuard server key → SSH host key not rechecked.
