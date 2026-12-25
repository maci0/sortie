# Architecture

Sortie ships one Go binary. Backends establish SSH access. Upload, setup, attach, logs, pull and rm share SSH code.

![The CLI manages session JSON, Git and backend selection. Grok and Antigravity report a Tailcat address through rendezvous. The external sortie-provider-NAME executable reports the address and optional host key on stdout. Profiles run over Tailcat SSH on cloud VMs or TCP SSH on your server or a provider machine.](../assets/diagrams/architecture.svg)

## Packages

| Package | Owns |
|---|---|
| `cmd/sortie` | `main`; the version string is the `-ldflags "-X main.version=..."` stamp, else the module version `go install ...@vX.Y.Z` embeds (README Install), else `dev` |
| `internal/cli` | command dispatch, `run` flags and launch rollback. `addCommand` registers dispatch, help and schema together in `commands.go`. `output.go` defines JSON output and errors, and `schema.go` defines the clispec capability document |
| `internal/backend` | the `Backend` interface and registry; `grok`, `agy`, `provider`, `ssh`; the cloud agent prompt. Sits above `vm`/`session`/`ntfy` (it dials and waits for addresses), below `cli` |
| `internal/vm` | SSH client: dial over tailcat (cloud) or TCP with known_hosts or a per-session pinned `HostKey` (`provider` only), keepalive, uploads, PTY attach with reconnect. Takes a `Conn` projection (transport/ID/addr/user/host_key), never a session record, so it imports no `session` package |
| `internal/remote` | the embedded scripts that run on the machine (`setup.sh`, `run.sh`, `toolchains.sh`, `launch.sh`, the `profile_*` launch profiles) and the per-session `vars` file |
| `internal/github` | REST calls: latest release, verified downloads, deploy keys |
| `internal/gitrepo` | local repo preconditions, GitHub remote parsing, `RepoOfDir` (a checkout's repo identity), and git invocation: the `GitCtx` runner, the `SafeConfigArgs` pins and the `GIT_CONFIG_*` strip |
| `internal/httpguard` | the `CheckRedirect` that holds a client's hops to its initial host and refuses an https-to-http downgrade, shared by the GitHub API, grok RPC and ntfy poll clients |
| `internal/ntfy` | waits for the VM's tailcat address on an ntfy topic; `AddressIn` parses a report and `WaitWith` is the wait loop, both shared by every rendezvous |
| `internal/session` | one JSON file per session in `$XDG_STATE_HOME/sortie` (`~/.local/state/sortie` when unset); `KnownBackend`, the one check both stored-file validation and `backend.Register` use. Branch/topic shapes delegate to `gitrepo.ValidBranch`/`ntfy.ValidTopic`; the Resolve restore fallback identifies a moved checkout's repo through `gitrepo.RepoOfDir` |
| `internal/execctx` | `exec.CommandContext` with process-group cancellation on unix, plain on Windows; for local `git`/`gh`, Antigravity's tmux calls and the external provider subprocess, which must not leave grandchildren holding the output pipes |
| `internal/retry` | exponential backoff; permanent errors |
| `internal/stall` | ends a transfer that makes no progress, never one that is only slow; for SSH uploads, `pull` and release downloads |
| `internal/version` | release-tag parse/order (`Parse`/`Compare`/`CompareTags`); cli's three-component self-update rule and github's cache pruning both use it, so a tag means the same in both |
| `internal/textbound` | rune-safe truncation of untrusted error bodies; shareable path/error rendering (`DisplayPath`, `RedactFSErr`), `HomeDir`, `SyncDir` (the durable-publish fsync shared by every writer layer), `HasControl` (the one control/invisible-format rule for shell-bound fields) plus `HasVariationSelector` (the variation selectors `HasControl` lets through for emoji, which a login, agent name or provider handle must also refuse), and `ReadCappedFile` |
| `internal/sshtest` | in-process SSH server for tests |
| `internal/libvirt` | the part of libvirt's RPC protocol that virt-manager and virsh need to list, describe and graph machines and open their console and VNC display; hand-written because the subset is small and a Go client library has no server side. Knows no sessions: `internal/cli/libvirt.go` feeds it |
| `internal/vnc` | speeds up a VNC display between a local viewer and a distant server: asks for JPEG, continuous updates and fences, which the viewer does not, and hides them from it. It delimits messages but decodes no pixels. `internal/cli/libvirt.go` uses it |
| `internal/deadnet` | HTTP connection that stops answering, for tests |
| `internal/tools` | build-tagged `tools` only: pins `govulncheck` (`golang.org/x/vuln`) in go.mod so `make vuln` runs the go.sum-verified binary, never a floating fetch; never compiled into the shipped binary |

## Dependencies

Direct requires in `go.mod`. The default is no new dependency; each one, and each bump, needs a "beats hand-writing it" reason recorded here:

| Module | Why this, not stdlib | Surface |
|---|---|---|
| `github.com/tailscale/tailcat` | WireGuard-tunnel SSH client (`NewClient`/`Addr`/`DialTCPPort` in `internal/vm`); no stdlib WireGuard. `ts_omit_*` tags (Makefile) compile out unused `tailscale.com` features. | compiled set, ~34 modules |
| `golang.org/x/crypto` | SSH client, handshake, known_hosts, agent (`internal/vm`, `internal/cli`), PQ-first exchange names; stdlib has no SSH client. | `ssh`, `ssh/agent`, `ssh/knownhosts` |
| `golang.org/x/term` | Terminal raw mode and size for attach (`internal/vm`, `internal/cli`); stdlib has no termios. | small |
| `golang.org/x/text` | NFC normalization for paths, Antigravity trust records, and deploy-key titles. Full case folding for backend names. | `unicode/norm`, `cases` |
| `golang.org/x/net` | IDNA/punycode for ssh host validation (`idna.Lookup` in `internal/backend/ssh.go`); hand-rolled IDNA is unsafe. | `idna` only |
| `golang.org/x/vuln` | Tool-only pinned `govulncheck` (see `internal/tools` above); nightly `make vuln`, not per-push. | not compiled |
| `gopkg.in/yaml.v3` | Decode Compose manifests and backend contexts into typed mappings. stdlib has no YAML decoder. | `internal/cli/fleet.go`, `internal/cli/config.go` |
| `golang.org/x/sys` | Windows only: directory sync (`internal/textbound/syncdir_windows.go`), the session store and journal locks (`internal/session/lock_windows.go`, `internal/cli/journal_windows.go`), private file creation for `diagnose` and the console output mode of `attach` (`internal/vm/winch_windows.go`); stdlib has none of them. | `windows` only (windows/amd64); a Linux test uses `unix` |

Supply chain: every module exact-pinned in `go.mod`, hashes verified against `sum.golang.org` in committed `go.sum`. The Makefile pins `GOPROXY`/`GOSUMDB`, empties `GOPRIVATE`/`GONOPROXY`/`GONOSUMDB`, re-derives `GOMODCACHE` (an ambient pre-seeded module cache is trusted without a `go.sum` re-hash), and forces `-mod=readonly`/`GOWORK=off`. Dependabot bumps `gomod` and `github-actions` weekly (`.github/dependabot.yml`). Workflows pin actions by full SHA, except the SLSA provenance reusable workflow, tag-pinned `v2.1.0` (full SHA in the workflow comment; the generator self-verifies and fails on a SHA pin). Releases ship a CycloneDX SBOM (`scripts/make-sbom.py`: `go list -deps` unioned over all release targets plus `go.sum` hashes; fails on an unclassified license or missing hash), `THIRD-PARTY-LICENSES.txt` (same script and license-file pick), `checksums.txt` covering the binaries, SBOM, `LICENSE` and `THIRD-PARTY-LICENSES.txt` (checked with `sha256sum -c` before publish), and SLSA provenance for every asset except the provenance file itself (subjects include `checksums.txt`). `update` verifies SHA-256 before replacing the binary, not the provenance. The full module graph (`go list -m all`, ~670 modules) is mostly `tailscale.com` test/tooling deps (e.g. golangci-lint), not shipped; the SBOM and license inventory cover only the compiled set.

Known pins to watch: `tailscale.com` is pre-release (`v1.105.0-pre.…`) exactly as `tailcat v0.8.0` requires: bump only with tailcat, never independently. Remote tailcat binary download (`internal/backend/cloud.go`) is version- and SHA-256-pinned and verified on the VM before execution.

## Adding a backend

Write `internal/backend/NAME.go` with a type that implements `Backend` and an `init` that calls `Register("NAME", factory)`. The factory gets the `run` backend options (including `host`). First add `"NAME"` to session's known-backend list (`knownBackends`): session validates stored files against it, and `Register` panics on unlisted names.

- `Provision` must set `s.Transport`, `s.Addr` and `s.User`; a replay on a session that records a handle and address must not provision a second machine. Cloud backends also set `s.Topic` before launch (persisted via `Env.Persist`, cleared once the address arrives), so a mid-provision rerun waits on the topic the running agent posts to, not a fresh one nobody posts to. Set `s.Agent` before anything can fail, so `Release` can clean up.
- `Cloud` returns true when the machine is disposable and its agent watches for `ReleaseFile` (`~/.sortie-release`, created by `run.sh` or `launch.sh` on exit unless `--keep`, or by `rm`'s wipe on a cloud VM); `provisionCloud` does the prompt and address wait for such backends.
- `Workdir` is the checkout path; `{id}` and `{repo}` are substituted. Use `remote.SessionDir + "/{repo}"` unless the provider checks the repo out itself.
- `Status` must not block for long; `status` and `ls` call it with a one-minute context (`probeTimeout`), except `ls`'s ssh dial, which uses the 20 s `versionProbeTimeout`; `provisionCloud` passes its own launch context. `rm` bounds its SSH probe with `probeTimeout` via `Probe` and does not call `Status`.
- A backend may also implement `Resume(ctx, s) (bool, error)` (only `grok` does): it re-opens the turn of an agent that ended early. `status` calls it while any profile still runs or for a session that runs none (and once when the run state cannot be read), `wait` on each poll that finds the run going (and once after a poll that cannot read the run state), interactive `attach`/`ssh` every two minutes (`resumeWhile`), and `provisionCloud` once when a `Finished` agent ends before posting its address. Resume reads `Status` before sending, again under the per-session trust lock so an overlapping caller sends no second follow-up, and once more after a lost response to adopt a follow-up that landed.
- A backend may also implement `Prunable(ctx, s) (bool, error)` (only `grok` does): `prune` forgets a session only when it returns true, which for Grok means the agent is archived or cancelled, not merely paused (a paused composer can still hold files). A backend without it is never pruned. `prune` bounds the check with `probeTimeout` through `ls`'s worker pool (`listProbes`) and never contacts the guest or releases anything.
- Tests inject clocks and sleeps for session timestamps, retry delays, SSH reconnects, and cloud locks. A test-only entropy reader covers ntfy topics. Production uses wall-clock time and crypto/rand.

## External providers

The `provider` backend (`internal/backend/provider.go`) delegates machine lifecycle to an executable named `sortie-provider-<NAME>` on `PATH` (`--provider=NAME` or `SORTIE_PROVIDER`). `<NAME>` is restricted to `^[a-z0-9][a-z0-9-]{0,62}$` so stored session files cannot name paths or flags.

- `sortie-provider-<NAME> provision`: receives `{"protocol":1,"session_id":"...","pubkey":"...","options":{"k":["v"]}}` on stdin (`options` is absent when no `--provider-opt` was given) and writes NDJSON objects to stdout, at most 64 KiB per line and 1 MiB in total. An early `{"handle":"..."}` line is persisted to `s.Agent` immediately for rollback on cancellation; the final object carries `handle`, `addr` (`host[:port]`), optional `user`, and optional `host_key` (`"<type> <base64>"`). Stderr lines go to progress output, sanitized. A replay on the same session is a no-op once the handle and address are recorded; without the address the plugin sees the same `session_id` and must return that machine, not a second one.
- `sortie-provider-<NAME> status <handle>`: prints `{"status":"running|stopped|refused|finished|failed|unknown","detail":"..."}`; `detail` reaches `sortie status` output only when the status is `unknown`.
- `sortie-provider-<NAME> release <handle>`: deletes the machine idempotently (exit 0 when already gone). A call that takes longer than 10 minutes, or 2 minutes into the cleanup of a failed launch, is stopped and the session kept for another `rm`.

Sessions provisioned by `provider` use `TransportSSH` (plain TCP SSH, no tailcat or ntfy). When `host_key` is returned, `internal/vm` pins that key for the session instead of reading `~/.ssh/known_hosts`. Before uploads and setup, `waitCloudInit` (`internal/cli/environment.go`) runs `cloud-init status --wait` if `/run/cloud-init/status.json` shows that cloud-init started. See the [cloud-init recipe](../backend/provider.md#cloud-init).

## Launch

![Sortie validates inputs, saves a session, prepares a managed Nomad leader or Gauntlet deploy key when needed, provisions the machine and connects over SSH. Shell, Gauntlet and script launches have distinct outcomes. Setup errors or cancellation trigger rollback.](../assets/diagrams/launch.svg)

For the k0s deployment, see the [worker architecture and network paths](../labs/grok-tailscale-kubernetes.md#architecture).

## Discovery and session control

[Backends](../backend/README.md) either provide a direct SSH endpoint or wait for a [rendezvous](../rendezvous/README.md). Cloud sessions record the selected channel: by default `boot` on Grok and `tailcat` on Antigravity (`recordedRendezvous`, `internal/cli/run.go`). An empty value is ntfy. For `tailcat` and `boot` the launcher opens a tailcat listener before it sends the prompt and closes it when the wait ends (`internal/backend/rendezvous_tailcat.go`). On Grok, whatever the channel, the launch also reads the address from tailcat's log on the VM and follows the agent's status through Grok's API (`internal/backend/grok_launch_watch.go`). `sortie recover ID` runs the same wait for a launch that was interrupted (`recoverLaunch`, `internal/cli/history.go`). Git ref discovery resolves the GitHub origin, loads a local GitHub token and verifies private visibility before provisioning any cloud profile. Tailnet discovery serves only the address over MagicDNS. SSH to cloud VMs still uses tailcat.

Launch settings resolve per field from explicit flags or Compose service fields, environment, the active context, then YAML defaults. `context use` saves the selection in `config.yaml`. Existing sessions resolve the backend from session state. See [contexts](../setup/README.md).

`config validate` and `config view` read local settings. `compose config` validates a manifest and previews its launch plan without provisioning. See [local configuration](../setup/README.md#local-configuration-commands) and the [example manifests](../../examples/README.md).

Fleet commands resolve names to numeric IDs. The event journal records observations, including repeated waits. Compose labels group sessions by manifest path and service. Collection records protect declared downloads during teardown. [Fleet workflows](../fleet/README.md) describes these controls, file staging and loopback forwarding. [Reconcile](../fleet/reconcile.md) previews or replaces unhealthy or missing workers that opt in. `health` probes the session over SSH and checks profile processes, containers, required loopback listeners or a recorded exit code. [Doctor and cache commands](../setup/diagnostics.md) check launch prerequisites and manage local release binaries.

## Detached workload supervision

On Unix, `-d` with `--ttl`, `--timeout` or `--publish` starts a local monitor for one workload. `-d --supervise` opts in without those settings. TTL runs from launch and requests safe removal on completion or expiry. A workload timeout runs from workload startup and requests a stop on expiry, retaining the session for recovery. With a later TTL, the stopped session stays until the TTL removes it. A foreground run hands that TTL to a monitor on Unix, unless it has downloads to collect. Published ports bind to loopback and forward over SSH. Monitor plans live in the session store’s `supervisor/` directory. Use `sortie supervisor status` to inspect them and `sortie supervisor start` to restart pending monitors after interruption. Deadlines and forwarding depend on the launcher staying online. Explicit `--rm` and `--download` require a foreground workload.

## Managed Nomad

A [Nomad worker](../profiles/nomad.md) without external servers uses a local single-server cluster by default. The launcher saves the session with the managed address in `nomad_ip`, then serializes server startup, verifies the server release and waits for a leader. It supplies `NOMAD_SERVERS` over SSH. A detached supervisor holds a lease until the agent exits. It rechecks sessions, nodes and jobs under the startup lock before idle shutdown. A failed state read blocks automatic shutdown. Server state persists under the session store’s `nomad/` directory.

The server binds HTTP and gossip to loopback and RPC to the selected trusted address. Use `sortie nomad status` and `sortie nomad logs` to inspect the server. `sortie nomad stop` first verifies there are no saved managed workers, live clients or unfinished jobs. `sortie drain ID` requests allocation migration from a verified worker while leaving the machine running. A manager catalog can opt into `sortie nomad start`. External servers and other profiles bypass managed startup.

The [job and node commands](../nomad/README.md) use the managed server's API. Job commands use the default namespace. Node commands take Nomad node IDs.

## On the machine

`~/.sortie/ID/` holds `vars`, `setup.sh`, `run.sh`, `toolchains.sh`, `bin/{gauntlet,microagent}` (plus a `zig` symlink for Zig projects), `microagent.toml` (mode 600, passed as `MICROAGENT_CONFIG`), `deploy_key` (only when one was created), `env` (with `--env-file`, mode 600, exported by `run.sh` into gauntlet's environment as `launch.sh` does) and `known_hosts` (github.com pinned), `run.log` and, once gauntlet ends, `exit-code`. The checkout uses the deploy key through `core.sshCommand` under host alias `sortie-github`, which no cloud VM URL rewrite matches, and sets `commit.gpgsign` and `tag.gpgsign` to false, overriding the cloud VM's global signing with the provider's key. `rm` deletes the directory after saving the log and checking for unpushed work.

A script profile (every profile but `gauntlet` and `shell`) uploads `vars`, `launch.sh`, `profile` (the built-in `internal/remote/profile_NAME.*` or the local script path given as PROFILE, run through its `#!` line; `geekbench` uploads `profile_bench.py`, started with `--geekbench-only`) and, for `--env-file`, `-e` or automatic Nomad configuration, `env` (mode 600, NAME=VALUE lines parsed locally by `parseEnvFile` and checked against the profile's keys by `checkProfileEnv`). `launch.sh` starts itself in tmux session `sortie-ID`; there it exports `env` in a subshell (or passes it to `docker run --env-file` when `--image` is set), tees the profile's output into `run.log`, and records `exit-code` like `run.sh`. A script profile has no checkout, so `rm` saves `run.log` and wipes the directory without the unpushed-work check.

Remote commands run through the user's login shell, which may be zsh: quote anything zsh expands, such as a tmux target starting with `=`.

[Paseo Bun](../profiles/paseo.md) resolves the latest stable maci0/paseo-bun CLI archive at each start. It verifies the release checksum on installation and reuses the version-and-digest cache. The daemon runs in the foreground with relay disabled. Use `sortie port` to reach it through SSH.

## Cloud agents

Grok creation uses the CLI login in `~/.grok/auth.json` and the Connect protobuf start RPC. Creation is attempted once, with the selected GitHub repo and branch.

Grok boots the active snapshot. A successful `SetPersonalEnvironmentJson` and matching readback can precede the build that applies the change. Every agent therefore receives its own tailcat bootstrap in the first prompt. A file lock serializes bootstrap retries. A sole launch can retry once, without repeating `--message`, if the agent ends its turn empty or reports `FAILED` before posting an address. If the agent refuses instead, by its words (`refusedLaunch`, `internal/backend/refusal.go`) or by ending its turn while the lock file that the bootstrap opens first is missing on the VM (`setupNeverRan`, `internal/backend/grok_machine.go`), `provision` (`internal/cli/run.go`) releases it and starts a new agent with its own topic and rendezvous: at most `launchAgents` (3), none after `DeclineWindow` (10 min) and none with `--message`. If the release fails, no agent is added and rollback runs.

Under a per-repo lock, `prepareGrokEnv` removes the `sortie-tailcat` terminal of older versions and its `true # sortie` start marker. The default `boot` rendezvous keeps one `sortie-tailcat-HASH` terminal per SSH key and bootstrap version, each with its own seed and a date. Later launches remove those not renewed for 90 days, and `system prune-boot` removes all. No command names a launch (`internal/backend/grok_boot.go`), so an older snapshot that holds the terminal stays usable. Without it, SSH starts through the agent. Any `boot` launch writes its own terminal if it is missing. See [boot](../rendezvous/boot.md). Only a sole pending launch (`cli.soleLaunch`) refreshes a missing or Sortie-managed `install` command. It prefetches pinned tailcat and Tailscale tarballs into `~/.cache/sortie` and runs base64-encoded `toolchains.sh` (marked `# sortie toolchains`). The bootstrap checks SHA-256 for cached and downloaded tarballs. User commands and other terminals survive. An explicit empty terminal list clears old entries.

Grok acknowledges but skips writes matching an earlier environment, including `{}`. Each write ends with a whitespace nonce derived from a process counter and random bytes, since a clock alone could repeat after a backward step. Sortie verifies the stored JSON value with `sameJSON` (`internal/backend/grokenv.go`) because Grok may reformat it, and skips resending an already-equal value.

The prompt asks the agent to download tailcat (pinned version and SHA-256), serve SSH for your public key only, post `tailcat=<address>` through the rendezvous provider (`internal/backend/rendezvous.go`, `--rendezvous`; see [rendezvous/](../rendezvous/README.md)) (8 tries with increasing waits, since providers share rate-limited egress IPs), then wait for RELEASE, which comes with `~/.sortie-release` or once tailcat has run `orphanAfter` (20 min) with no machine connected. It says what the access is for and, on Grok, where the agent can check that the owner asked; [the wording was measured](../labs/grok-hold-prompt.md). The server runs from a key saved with `genkey --fixed-region` under a shell loop that restarts it, so a crashed server returns on the same address. Before holding, the agent carries out `--message` (prompt text, validated by `backend.ValidateMessage`). The agent installs nothing: on a cloud VM `run.sh` runs `toolchains.sh` before gauntlet and sources `~/.profile`. `toolchains.sh` runs the repository's `.sortie/install.sh` if present, else installs what the repository pins and is missing (Go from `go.mod`, uv and `uv sync --frozen`, Node from `.nvmrc`/`.node-version`, bun, rustup, shellcheck), each download checked against its publisher's checksum list, and puts `~/.local/bin` and `~/.cargo/bin` on PATH in `~/.profile`. A failed install is reported and gauntlet starts anyway. On Grok the wait is one command that checks every 30 s and ends at release. On Antigravity the agent repeats a command that checks once after 540 s. The tailcat address is the server's WireGuard key, so the SSH host key is not checked again.
