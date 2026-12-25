# Threat model: sortie

Last reviewed: 2026-12-11 (ghrunner in-container installs and the GitHub-side agent list
re-checked 2026-12-12; local git hardening and the §2.1 lists 2026-12-24). Scope: this repository, read from code and deployment artifacts. Owner
and review cadence: not named (§9).

Sortie assumes a trusted single-user host. The Go CLI (`cmd/sortie/main.go` → `internal/cli`) checks local prerequisites for `sortie run PROFILE`, starts a Grok VM, Antigravity environment, user-owned SSH server or machine provisioned by `sortie-provider-<NAME>` on `PATH`, then runs the profile over SSH.

- `gauntlet` uploads gauntlet, microagent, a per-session deploy key and the microagent config, clones the repo and runs gauntlet in tmux.
- `shell` provisions only the machine.
- Scripts include built-ins (`k0s`, `nomad`, `paseo`, `ghrunner`, `bench`, `geekbench`, `blender`) and operator scripts (PROFILE paths containing `/`).

See §2.3 for optional listeners. The CLI delegates authentication to SSH, TLS to
GitHub, the Tailscale relays, ntfy.sh, the cloud providers, or the external provider executable. Some operations rely on the secrecy of a random value.

Findings identify threats and locations. Vulnerability fixes belong to sec-review, CVE
inventory to deps-review.

## 1. Risk-ranked summary

Code comments and `SECURITY.md` cite these stable IDs. T1 to T12 are in rank order; T13 to
T15 rank by their impact column.

| # | Threat | Boundary | Impact / exploitability | Evidence |
|---|---|---|---|---|
| T1 | Client-side release integrity is same-origin only: a binary and its SHA-256 come from the same GitHub release, and `update` replaces the running executable, so a compromised release account or workflow ships a matching checksum. The workflow publishes SLSA provenance for every asset; no client code verifies it. On Windows, `update` (not `update --check`) refuses before any token lookup, API call, or download. | B2, B11 | Critical (code execution as the user on next run); needs GitHub or release compromise | `internal/github/github.go` `FetchLatest`, `FetchRelease`, `checksumFor`; `internal/cli/update.go` `update`, `replaceFileAt`; `.github/workflows/release.yml` `provenance` job |
| T2 | A fake tailcat address sent through the rendezvous (the launcher's tailcat listener by default and with `--rendezvous=boot`, an ntfy topic, `refs/sortie/<topic>` with `--rendezvous=gitref`, or the tailnet host `<topic>` with `--rendezvous=tailnet`) is accepted when it is the only report before a read (two different addresses are refused at once, `ErrConflict`; `--rendezvous=tailnet` reads only from Tailscale address ranges, `tailnetOnly`), and the tailcat path does not check the SSH host key (`ssh.InsecureIgnoreHostKey`). The listener's address, or the topic, is the only secret guarding the report. Both are random. With `--rendezvous=boot` the VM's gate, which receives the listener's address, has keys derived from the seed in the Grok environment and the agent ID, so whoever holds both can pose as it. The listener's address is visible to the cloud provider (prompt), to processes on the VM and, on agy, to other local processes (prompt on the `agy` argv), and works only until the launch ends. A topic is visible to the cloud provider, ntfy.sh (or anyone with read access to the private gitref repository, or any member of the tailnet), and, on agy, other local processes (prompt on the `agy` argv). | B3, B4, B6 | High; needs topic disclosure. The client then dials the attacker's server and offers it the key-file signer and an interactive session | `internal/ntfy/ntfy.go` `NewTopicFrom`, `WaitAddress`, `poll`, `addrRe`; `internal/backend/rendezvous.go`; `internal/backend/rendezvous_tailcat.go` `receive`, `bootGateAddr`; `internal/backend/grok_boot.go` `bootTopicFor`; `internal/vm/vm.go` `dialTailcat`, `authFor`; `internal/backend/cloud.go` `cloudPrompt`, `provisionCloud`; `internal/backend/agy.go` `launch` |
| T3 | Secrets on the machine are readable by every process running as the SSH user there: `microagent.toml` and `deploy_key` for gauntlet, the `env` file (and the token file the k0s profile writes from it) for script profiles. sortie adds no isolation between workload and secrets, except `ghrunner`, whose jobs run in a rootless Podman container as the unprivileged `sortie-runner` user and reach neither the login user's files nor host sudo; `--sandbox-write ~/.cache` is a gauntlet flag `run.sh` adds for review runs. On cloud VMs `run.sh` runs `toolchains.sh`, which runs a repository's `.sortie/install.sh` as the SSH user, and sources `~/.profile`, which the cloud agent and that script may write. | B7, B9 | High if repo content, the cloud agent, or a profile's workload is hostile | `internal/cli/run.go` `install`; `internal/cli/profile.go` `launchProfile`; `internal/remote/run.sh`; `internal/remote/toolchains.sh`; `internal/remote/launch.sh`; `internal/remote/profile_k0s.sh` |
| T4 | Secrets persist on the machine until wipe. Cloud rollback releases the agent without wiping, so files stay until the provider recycles the VM. `rm --force` on an unreachable machine writes a fsynced `ID.dropped` `unreachable:` record, then forgets the session without wiping; the machine files remain. | B7 | High (long-lived config; a deploy key is dead only after GitHub deletion succeeds); needs machine or provider access | `internal/cli/run.go` `rollback`; `internal/cli/cmds.go` `removeOne`, `drain`, `wipeCmd`, `writeDroppedWorkAt` |
| T5 | The per-session deploy key is write-capable (`read_only: false`) and stays valid on GitHub until `rm` or rollback deletes it. A lost create response is reconciled (`FindDeployKey` adopts a server-side key by title and key); `rm` and rollback also sweep by title (`DeleteDeployKeysByTitle`). A deleted session file still strands its key. | B8 | Medium-high: push rights to one repo | `internal/github/github.go` `AddDeployKey`, `FindDeployKey`, `DeleteDeployKey`, `DeleteDeployKeysByTitle`; `internal/cli/run.go` `start`, `rollback`; `internal/cli/cmds.go` `removeOne` |
| T6 | An agy launch permanently adds the local directory to agy's `trustedWorkspaces` and starts `agy --dangerously-skip-permissions`. For script profiles the directory is the current working directory. One launch in an untrusted directory grants lasting trust. | B1 → agy | Medium; triggered by the operator's own invocation | `internal/backend/agy.go` `trustAgyWorkspace`, `launch`; `internal/cli/run.go` `prepare` |
| T7 | `pull` streams a git bundle from the machine and fetches it into the local repo. A hostile or fake machine controls the objects and refs fed to local git and what the operator later checks out. `pull` fetches only into `refs/remotes/sortie-<id>/*` and never merges or moves a local branch, and git refuses a bundle that does not connect to local history; it still admits any object the remote names. `setup.sh` turns `commit.gpgsign`/`tag.gpgsign` off in the checkout, so pulled commits carry no provider signature to check. | B10 | Medium; needs a hostile machine | `internal/cli/cmds.go` `pull`, `worktreeCmd`; `internal/remote/setup.sh` |
| T8 | SSH key offering is split by transport: the ssh backend offers the key file plus every ssh-agent key (`auth`); a tailcat server gets only the key-file signer (`authFor`, `fileKeySigner`). Residual: unrelated agent keys reach the operator's own server, and the file-key signer reaches a fake tailcat server that wins T2. The provider backend authorizes the public half of the key file, or, when no usable key file exists, of the first ssh-agent key that is no certificate (`UsablePubKey`), and the dial then offers the file key plus every agent key (`auth`). | B5, B6, B13 | Medium-low: signatures are bound to the session and not replayable; an agent key's public half reaches a provider | `internal/vm/vm.go` `auth`, `authFor`, `fileKeySigner`, `HasUsableKey`, `FileKeyPubAndErr`, `UsablePubKey`; `internal/cli/run.go` `prepare` |
| T9 | Local session state is shape-validated, not authenticated. A second local user cannot plant a file (unix `openSessionFile` refuses symlinks, non-regular files, modes wider than 0600, and foreign owners), but a same-user writer can craft a well-formed file that later commands dial, wipe, or delete keys for. Gauntlet args, which may contain secrets, are stored in plaintext (0600) and not printed by `ls`. `host_key`, which `dial` prefers over `known_hosts`, is accepted only on a `provider` session (its only writer), so a crafted file naming any other backend is refused rather than dialled. | Local disk → client | Medium-low: same-user attacker | `internal/session/session.go` `validate`, `Load`, `save`, `Resolve`; `internal/session/fileguard_unix.go` `openSessionFile`; `internal/cli/cmds.go` `list` |
| T10 | Remote downloads trusted by origin or first use, then cached without re-hashing. Zig: URL and SHA-256 come from the same `ziglang.org` index. `toolchains.sh` (cloud VMs, and the Grok environment's install): Go's SHA-256 comes from `go.dev/dl`, Node's from the release's `SHASUMS256.txt`, uv's, bun's and rustup's from a checksum file beside the download on the same host, and uv and bun are the latest release unless the repository's `required-version` or `.bun-version` limits them; shellcheck comes from apt. Profiles: k0s and nomad check a SHA-256 constant from the vendor's checksum file; Geekbench checks a SHA-256 recorded at first download (Primate Labs publishes none) and its `bench` download is byte-pinned (HTTP 200, exact pinned byte count). `blender` downloads nothing: it runs a `blender` binary already on the machine. The ghrunner image is pinned by registry digest, but the runner installs packages with `apt-get` inside the container (no version pins) and downloads Node from `nodejs.org` against a SHA-256 constant whose source signature is not checked (`profile_ghrunner.sh` `NODE_URL`, `NODE_SHA256`, `RUNNER_PACKAGES`). Every cache under `~/.sortie/<tool>/<version>` is reused on an existence check, and the SSH user can write it; k0s and nomad binaries then run as root. | B12 | Medium-low: poisoned index, vendor compromise, or same-user cache tampering executes on later runs | `internal/remote/setup.sh` (Zig block); `internal/remote/toolchains.sh`; `internal/remote/profile_k0s.sh`, `profile_nomad.sh`, `profile_ghrunner.sh`; `internal/remote/profile_bench.py` `install_geekbench`, `curl_fields` |
| T11 | Resource exhaustion, mostly bounded (§6). Unbounded in bytes or time: interactive `attach` (reconnects until cancelled), `logs` (`tail -F`), streamed `RunCtx` output in `streamCmd`. No cap on sessions or concurrent launches. | All network boundaries | Low: self-inflicted or hostile-server driven | `internal/vm/vm.go` `RunCtx`, `Attach`, `Interactive`; `internal/cli/cmds.go` `streamCmd`, `logs` |
| T12 | Local tools (`git`, `gh`, `agy`, `tmux`) are found via `PATH` and run with the caller's environment. Env vars redirect key, agent socket, config, token, state, cache, and provider-binary locations. Relative `SORTIE_SSH_KEY`, `SSH_AUTH_SOCK`, `XDG_STATE_HOME`, `XDG_CONFIG_HOME`, `XDG_CACHE_HOME` and `MICROAGENT_CONFIG` values are refused. | B1 | Low for interactive use; relevant when automation wraps the CLI | `internal/vm/vm.go` `KeyPathErr`, `AgentSockErr`; `internal/session/session.go` `StateDirErr`; `internal/cli/cli.go` `cacheDir`; `internal/cli/run.go` `checkMicroagentConfig`; `internal/github/github.go` `TokenCtx` |
| T13 | Script profiles can run with root on the machine. k0s and nomad need root or passwordless `sudo -n` and run their agent as root; `bench`/`geekbench` raises `vm.max_map_count` (directly as root, else `sudo -n tee`) for the run and restores it; nomad installs `unzip` with `apt-get` when missing; ghrunner uses root to install podman with `apt-get`, create the `sortie-runner` user and its `/run/user/UID`, then runs the runner and its jobs as that user, with root inside the container (`sudo` works for job code, no Docker); the runner also installs its job packages with `apt-get` inside the container and extracts a Node tarball from `nodejs.org` as root there (`profile_ghrunner.sh` `inner`), with no cgroup limits on machines without systemd. `--image` runs the profile with `docker run --privileged --network host` and the session dir (env file included) bind-mounted, falling back to `sudo -n docker`; the image is whatever the registry serves for the reference. A custom script (a PROFILE path containing `/`) runs any operator script; built-in `blender` runs as the SSH user with `--disable-autoexec` and downloads nothing. On the ssh backend the machine is the operator's own server; on the provider backend it is whatever the provider created. | B9, B12 | Medium-high on the ssh backend (root on a persistent host); by design, chosen by the operator | `internal/remote/launch.sh`; `internal/remote/profile_k0s.sh`, `profile_nomad.sh`; `internal/cli/profile.go` `readProfile` |
| T14 | Without a license, `geekbench` (or `bench` with `GEEKBENCH=6`) uploads Geekbench results, including system details, publicly to browser.geekbench.com. With a license, `GEEKBENCH_KEY` and the license email are on the `geekbench6 --unlock` argv while the unlock runs, visible in the machine's process table. | B9 | Low: opt-in, documented in the profile header | `internal/remote/profile_bench.py` `run_geekbench` |
| T15 | The `provider` backend runs `sortie-provider-<NAME>`, found by `PATH` lookup, as the caller with the caller's environment, and trusts its NDJSON report: the session ID, the public key, and the `--provider-opt` values go to it on stdin, and the address, user, and optional `host_key` it prints are dialed with no other authentication. The name (`--provider` or `SORTIE_PROVIDER`, folded like a backend name) only selects that lookup; it cannot name a path or flag. Whoever answers the lookup chooses the machine that then receives the uploaded secrets, and supplies the host key the session pins. `--provider-opt` is where vendor API tokens naturally go: the value is on the sortie argv (readable by same-user processes) and on the provider's stdin, never in the session file or on the machine. `release` needs the same executable on `PATH`, so a provider removed from `PATH` strands its machine. | B13, B5, B7 | Medium-high; needs a shadowed `PATH` entry or a hostile provider vendor | `internal/backend/provider.go` `lookPath`, `Provision`, `Release`, `parseProviderAddr`, `validProviderHandle`; `internal/cli/cli.go` `parseRunFlags`; `internal/vm/vm.go` `UsablePubKey`, `pinnedHostKey`; `internal/session/session.go` `ValidProviderName`, `ValidHostKey` |

## 2. Attack surface inventory

### 2.1 Entry points

The local CLI is the only user-facing surface (`internal/cli/cli.go` `dispatch`, `parseRunFlags`).

- **Global flags:** `-o`/`--output` (`auto`, `text`, `json`), which must precede the command
  (`parseGlobalFlags`); a misplaced one is a usage error naming the global flag, not an unknown
  flag (`misplacedGlobalOutput`). Under `json`, data commands emit a document or a stream of JSON lines. Errors use a stderr envelope (`internal/cli/output.go` `emit`, `Main`). `internal/cli/schema.go`
  `schemaCommands` declares each command's fields and error kinds; `TestSchemaEntries` and
  `TestJSONOutputMatchesSchema` check both directions.
- **Commands:** `run`, `attach`, `logs`, `ssh`, `status`, `wait`, `pull`, `ls`/`list`, `prune`, `rm`
  (a session ID, a Grok agent ID with `--force`, or `--all`), `doctor`, `update`,
  `version`/`--version`/`-version`/`-v`, `schema`, `help`, `profiles`, `info`, `completion`, `ps`,
  `inspect`, `rename`, `exec`, `start`, `stop`, `restart`, `resume`, `keepalive`, `port`, `stats`, `top`,
  `snapshot`, `diff`, `cp`, `sync`, `artifacts`, `export`, `archive`, `events`, `history`, `journal`, `diagnose`, `recover`, `session`, `batch`, `compose`, `lock`, `config`, `context`, `reconcile`, `health`, `budget`, `cache`, `cache-save`, `system`, `drain`, `supervisor`, `nomad`, `job`, `node`, `skill` and `manager`. `doctor` for the `grok`
  backend also enumerates the account's live agents launched by sortie and lists untracked ones
  for `rm --force AGENT` (`internal/cli/doctor.go` `grokAgentChecks`;
  `internal/backend/grok_agents.go` `GrokSortieAgents` via `ListBackgroundComposers`, confirming
  the `promptMark` in the first human message; a match lost before naming stays undetected).
  An unknown command is a usage error (exit 2) that does not echo the argument. `doctor` for the ssh backend dials the server and
  probes its tools (`internal/cli/doctor.go` `probeServer`); for the provider backend it only looks
  for `sortie-provider-<NAME>` on `PATH`.
- **`run` flags:** `--backend`, `--host` (ssh only), `--provider` and `--provider-opt` (provider
  only), `--message` (cloud only), `--detach`/`-d`, `--keep`, `--rendezvous`, `--name`, `--label`/`-l`,
  `--replicas`, `--parallel`, `--upload`, `--setup` (local Bash scripts sent on SSH stdin), `--download`, `--workdir`/`-w`, `--pull`, `--publish`/`-p`,
  `--timeout`, `--ttl`, `--connect-attempts`, `--restart`, `--supervise`, `--rm`, `--dry-run`,
  `-i`/`--interactive` and `-t`/`--tty` (accepted, no effect),
  `--env-file`, `-e`/`--env` (gauntlet and script profiles only), `--image`, `-h`/`--help`. PROFILE
  (a `remote.Profiles` name other than `custom`, or a path containing `/` for a custom script) comes
  after the flags; arguments after PROFILE go to the profile, and anything before PROFILE is a usage
  error. An unknown flag is a usage error before any machine starts, and the message does not echo
  the flag name or argument (`parseRunFlags`; pinned by `internal/cli/help_test.go`
  `TestLaunchNeedsRun`). A `-e` error repeats the name only in upper case, because another word may be a value (`checkEnvKey`). `--image` is refused for `gauntlet` and `shell`, `--env-file` and `-e` for
  `shell`; `shell` takes no arguments (`internal/cli/cli_test.go` `TestParseRunFlags`). Other built-in profiles check theirs in `profileArgs` (`internal/cli/profile.go`). `--provider-opt` takes
  `KEY=VALUE` with no control characters and no whitespace in the key; values are unconstrained and
  are visible on argv. Keep vendor credentials in provider configuration (T15).
- **Environment:** `SORTIE_BACKEND`, `SORTIE_HOST`, `SORTIE_PROVIDER`, `SORTIE_NOMAD_MODE`, `SORTIE_NOMAD_IP`, `SORTIE_NOMAD_IDLE`, `SORTIE_NOMAD_TLS_DIR`, `SORTIE_NOMAD_TOKEN_FILE`, `SORTIE_RESTART_RETRIES`, `SORTIE_SSH_KEY`, `SSH_AUTH_SOCK`,
  `TMUX_TMPDIR` (agy backend), `MICROAGENT_CONFIG`, `GH_TOKEN`/`GITHUB_TOKEN`, `XDG_STATE_HOME`, `XDG_CONFIG_HOME`, `XDG_CACHE_HOME`,
  `LocalAppData` (Windows cache fallback, absolute only), `TERM` (falls back to `xterm-256color` when it holds spaces or
  controls, `internal/vm/vm.go` `hasBadTermChars`). Path variables trim ASCII whitespace only;
  token variables trim Unicode spaces and edge format runes (`textbound.TrimEnvToken`).
- **Local files read:** SSH private key (`KeyPath`, no-follow, 1 MiB cap, `readCappedKey`);
  `~/.ssh/known_hosts` (ssh backend); microagent config (gauntlet profile, no-follow,
  `checkMicroagentConfig`); `~/.grok/auth.json` (`grokToken`, no-follow, 1 MiB decode cap);
  `~/.gemini/antigravity-cli/settings.json` (read and rewritten by `trustAgyWorkspace`); session
  store; `config.yaml` (known YAML fields, no-follow regular file, 1 MiB cap); the custom script
  profile and `--env-file` (`readLocalFile`: no-follow regular file, 1 MiB cap
  `maxProfileFileBytes`).
- **Local tools via `PATH`:** `git` (every call carries the `safeGitConfig` pins, through
  `gitrepo.GitCtx`, `configRead` or `SafeConfigArgs`), `gh auth token` (token fallback), `agy` and `tmux` (agy backend),
  `bun` and the browser opener `xdg-open` or `open` (`manager`), `systemctl --user` (`supervisor enable|disable`), `tailscale status` (`doctor`),
  `sortie-provider-<NAME>` (provider backend and `doctor --backend=provider`), which runs as the
  operator with the caller's environment (T15).
- **Outbound network:** `api.github.com` and GitHub release download hosts; `github.com` and the package
  registry for `manager`; `releases.hashicorp.com` for the managed Nomad server; `tailcat.dev`
  (relay list, at most once a day unless a connection fails, kept in the user cache dir) and Tailscale's DERP relays; `ntfy.sh` with `--rendezvous=ntfy`;
  `api2.cursor.sh` (Grok Connect RPC, `internal/backend/grok.go` `cursorRPC`); SSH to the
  operator's server, over tailcat to a cloud VM, or to whatever address an external provider
  reports (any host, host key pinned from that same report, T15).
- **Code run on the machine:** embedded `setup.sh`, `run.sh`, `launch.sh`, and
  `profile_*.sh`/`profile_*.py` (`internal/remote/remote.go` `//go:embed`, `profiles`,
  `ProfileScript`); the operator's custom script (a PROFILE path containing `/`); `sortie ssh` commands.
- **Repo scripts:** `scripts/sortie-git-safe.sh` (operator-run hardened `git` wrapper) and
  `scripts/grok-*.sh`, all shellchecked by `make check`. The `grok-*.sh` helpers for the Grok
  cluster docs are not release assets and are not reviewed by this model.

### 2.2 Inputs that arrive from outside a trust boundary

- **Tailcat listener:** open during a cloud launch with the default channel or `--rendezvous=boot`,
  reachable only with its random address. Port 1 reads at most 4096 bytes in 30 s per connection;
  `tailcat=<address>` is matched by the ntfy parser and nothing else is answered
  (`internal/backend/rendezvous_tailcat.go` `receive`). See T2.
- **ntfy poll body:** unauthenticated; `tailcat=<address>` matched by `addrRe`, topic
  `PathEscape`d into one path segment, body capped at 8 MiB and 4096 messages, redirects held to
  the initial host and scheme (`internal/ntfy/ntfy.go` `poll`, `pollClient`). See T2.
- **GitHub API JSON:** release tag (confined by `validReleaseTag` before any cache path join),
  asset URLs (`urlAllowed`: https on GitHub hosts only), checksum file (16 MiB cap, leading BOM
  stripped in `checksumFor`), deploy-key IDs. Every `/repos/` path is built by `repoEscaped`; API
  JSON decode is capped at 4 MiB (`internal/github/github.go` `api`).
- **Grok RPC replies:** agent ID from the start reply (refused if empty or carrying control
  characters, `internal/backend/grok_launch.go` `launch`); composer status mapped to a closed enum,
  an unrecognized status reading as `Unknown` (`internal/backend/grok.go` `StatusErr`); the
  repo's personal environment JSON, which `launchEnvironment` rewrites and `deployGrokEnvFrom` writes
  back and confirms (`internal/backend/grokenv.go`). Reply decode is capped at 4 MiB
  (`rpcPayload`).
- **agy log** (`--log-file`), scanned for provider errors (`internal/backend/agy.go` `StatusErr`,
  `agyLogTail`).
- **Remote output the client parses:** `exit-code` (refused unless an integer in 0..255,
  `internal/cli/cmds.go` `wait`); the `ssh` remote exit status (same range, `exitCodeForRemote`);
  `sha256sum` output for verified uploads (`internal/vm/vm.go` `UploadVerifiedCtx`); installed
  versions (`releaseTag`, then `validVersion` before saving); the `rm` work-check listing
  (`drain`); the `pull` bundle.
- **External provider stdout:** NDJSON objects, one per line; `handle` bounded and refused if it is
  not UTF-8, carries control characters, starts with `-`, or contains space, `/`, `@` or `;`;
  conflicting handles refused; `addr` through `parseHost` with `user@` refused in either field;
  `host_key` must be canonical `<type> <base64>`. stdout is capped at 1 MiB and a line at 64 KiB,
  256 KiB of stderr is logged and the rest discarded, and each stderr line is single-lined and home-redacted before it reaches
  progress output (`internal/backend/provider.go` `Provision`, `providerStderr`). See T15.
- **Repo-controlled content on the machine:** the cloned branch and `build.zig.zon`'s
  `minimum_zig_version`, which `setup.sh` accepts only as `[0-9A-Za-z._+-]` with no leading dot and
  no `..`.
- **Zig index** (`https://ziglang.org/download/index.json`): tarball URL must match
  `https://ziglang.org/*` and the shasum must be 64 lowercase hex before use; both fetches pin
  `--proto '=https' --tlsv1.2` (`internal/remote/setup.sh`).
- **Profile downloads:** k0s from GitHub releases, nomad from `releases.hashicorp.com`,
  Geekbench from `cdn.geekbench.com` (redirects off that host refused in `install_geekbench`).
  Paseo fetches the latest maci0/paseo-bun release and matching checksum over HTTPS at each start. The release and checksum share a publisher. The cluster profiles fetch with `curl --proto '=https' --proto-redir '=https' --tlsv1.2`. The
  Geekbench tarball is extracted only if every member is a regular file or directory under its
  top-level directory with no `..`.
- **Container image** named by `--image`, pulled by the machine's docker from its registry.
- **ghrunner image** `ghcr.io/actions/actions-runner`, pulled by digest into `sortie-runner`'s rootless Podman store; jobs it runs are code from the operator's repository or organization (a fork pull request on a public repository included). Before registering, the runner installs `RUNNER_PACKAGES` with `apt-get` inside the container and downloads Node (`https://nodejs.org/dist/v26.15.0/...`, SHA-256-pinned, signature not checked) extracted as root in the container (`internal/remote/profile_ghrunner.sh` `inner`, `NODE_URL`, `NODE_SHA256`). A job-started hook (`ACTIONS_RUNNER_HOOK_JOB_STARTED`, mounted read-only) empties the runner home outside `_work` and the workspace before each job on a non-ephemeral runner, as worker cleanup, not as a boundary between jobs: a job still runs with root in the container and outbound network (`slirp4netns`, no host loopback).
- **Env-file values** are operator input that profiles partly splice into config: nomad allows
  only address and name characters in values spliced into HCL; k0s allows only address characters
  in `NODE_IP` and a lowercase DNS name in `NODE_NAME`, which join the single
  `--kubelet-extra-args` string. ghrunner allows only `https://github.com/OWNER[/REPO]` URLs and `[A-Za-z0-9_.,-]` labels, and pipes its token to the container on stdin.

### 2.3 Optional listeners and services

The Go CLI ships no HTTP or RPC server, webhook, cron job, admin or debug endpoint. `port` and `--publish` open local loopback listeners for SSH forwarding. Anyone who can reach those ports can use the forwarded service. On Unix, a local supervisor can hold a detached run's published port open after the initiating CLI exits and can stop or clean up workloads on a deadline. `internal/sshtest` and `internal/deadnet` are test-only.

`libvirt` listens on a Unix socket (mode 0600 in a directory of mode 0700) without further authentication. Whoever can connect gets a shell and the VNC display of every reachable session, as the local user already can with `ssh` and `port`. A display travels as a file descriptor over that socket, so no TCP port opens. Requests are capped at 1 MiB, clients at 32, and consoles and displays at 16 each per client (`internal/libvirt`). Machine readings are parsed as bounded numbers, addresses and an `[A-Za-z0-9_]` architecture. Other text from a machine, such as its system and device names, loses control characters, is cut to 200 characters and is escaped in XML (`parseMachine`, `clip`). The last readings, which include addresses but no secrets, are saved in `libvirt/machines.json` (mode 0600 in a directory of mode 0700), at most 8 KiB per machine, and pass the same parser when loaded (`internal/cli/libvirt.go` `load`, `save`). Before a user opens anything, a machine can make Sortie keep at most 64 KiB of a reading, 64 KiB of a shell's output and the picture of its display (`internal/cli/libvirt_ready.go`, `internal/vnc`). That picture stays after the window closes, without clipboard contents, and Sortie releases the keys that were held down. Sortie fetches pictures for up to 1/64 of the computer's memory (384 MiB to 2 GiB) and keeps those of closed windows up to 4/3 of that (`limits`). A server that sends more than 2^27 bytes and pixels between two requests without a viewer is disconnected.

The console shows typed keys before their echo only at the end of a line, at a prompt that echoed before or at the first prompt of a shell (`internal/echo`). A program that turns the echo off there without another prompt makes a secret appear on the user's screen for one second or four round trips, whichever is longer. Machine output is followed with bounded memory: 80 cells, 4 KiB of an escape sequence, 16 prompts and 256 keys. `FuzzScreen` checks that the screen ends up as without predictions.

`screenshot` reads a VNC server on the machine through SSH and opens no local port. It accepts displays up to 2^25 pixels, rejects rectangles outside the display and compressed data larger than the raw display, reads at most 1 KiB of a refusal and stops after 2 minutes (`internal/cli/screenshot.go`). `FuzzReadFrame` covers the parser. `internal/vnc` decodes the display of a machine and gives the local viewer only plain pixels, pointer shapes, names, sizes and clipboard texts in messages that it writes itself. It accepts displays up to 2^25 pixels, pointers up to 2^20, 64 MiB of compressed data per area, clipboard texts up to 16 MiB and names up to 64 KiB. It rejects areas outside the display and progressive JPEG, whose size says nothing about the time to decode it, and ends the display on a message it does not know. JPEG and zlib decoding are Go's. A viewer gets new pixels only when it asks, so a machine can use one CPU thread of Sortie, but not flood the viewer. `FuzzMessages` and `FuzzPaint` cover both directions and the decoders.

Managed Nomad runs a separate, checksum-pinned server binary under the local account. Its HTTP API and gossip bind to loopback. RPC binds to a selected private or loopback address. HTTP and RPC use mutual TLS only with `SORTIE_NOMAD_TLS_DIR`, and ACLs only with `SORTIE_NOMAD_TOKEN_FILE`. Protect the host, network and persistent state. Job submission grants execution on clients. The Nomad supervisor uses a file lock and a detached process. See [Nomad](../profiles/nomad.md). The [Paseo](../profiles/paseo.md) worker binds its daemon to loopback and disables relay.

On Linux and macOS, `manager` clones the latest release tag of maci0/sortie-manager, installs its locked dependencies without their scripts, runs its server with `bun` as the caller and opens the `http://127.0.0.1:PORT/login#TOKEN` link it prints. Only HTTPS to GitHub authenticates the clone (`internal/cli/manager.go` `managerDir`, `runManager`).

Review Compose manifests as executable input. They select machines, scripts and files for upload. Opted-in Compose services can also be launched by `reconcile --yes`. Protect `config.yaml`: changing the active context or defaults can redirect new launches. Names and labels are operator-visible metadata. Treat downloaded files, run logs and telemetry as potentially sensitive.

A single launch uses `run PROFILE`. Compose can also launch declared profiles. The CLI has no catch-all launch (`TestLaunchNeedsRun`). The `grok` CLI is not invoked; Grok is driven over Connect RPC with the CLI's stored login.
The provider backend runs a local executable and adds no listener to the binary.

## 3. Trust boundaries and data flow

- **B1 Operator → CLI.** Argv, env vars, and local files are the operator's own. Same-user
  processes are inside the boundary (T9, T12).
- **B2 CLI → GitHub (HTTPS).** Authenticated with `GH_TOKEN`/`GITHUB_TOKEN` or `gh auth token`
  (`TokenCtx`). The token is sent only as the `Authorization` header to `api.github.com`; the API
  client refuses redirects to another host or an https-to-http downgrade (`apiClient`). Release
  downloads carry no `Authorization` header (`downloadTo`). Script-profile launches fetch no
  releases and need no token; `update` falls back to anonymous calls with a warning.
- **B3 CLI → cloud provider and agent.** Grok: the prompt goes in the
  `StartBackgroundComposerFromSnapshot` RPC body to `api2.cursor.sh`, authorized by the
  `cursor::session` key from `~/.grok/auth.json`; the RPC client holds redirects to the initial
  host. The shared environment contains no new session topic. agy:
  the prompt is an argv element of `tmux new-session ... agy ... -i PROMPT`. The prompt carries the
  SSH public key (type and blob only, `validPubkey`), the listener's address (`tailcatAddrRe`) or the ntfy base
  URL and topic (`validPromptBase`, `validPromptTopic`), a pinned tailcat version and SHA-256, wait intervals,
  and the operator's `--message` (`ValidateMessage`: valid UTF-8, at most 4000 bytes, no controls
  but newline and tab; prose, not spliced into a shell block). It is an instruction to an LLM, not
  an enforced contract (A3). `Resume` sends a fixed follow-up (`holdFollowup`) only to an agent
  whose status reads `Finished` and whose last message is readable and lacks the word `DECLINED`.
- **B4 Cloud agent → CLI via the rendezvous.** By default the VM sends its address over WireGuard to a
  tailcat listener in the CLI. The relays carry only ciphertext and cannot forge a report. The
  listener's address, with its pre-shared key, is random per launch and never stored by the CLI. It appears in
  the prompt (on agy also in the local `tmux` and `agy` argv) and in the VM's `./tailcat` argv, and with
  `--rendezvous=boot` the CLI sends it to the VM's gate; it is the only protection, and it dies with the launch (`TailcatRendezvous`). With
  `--rendezvous=ntfy` the address crosses a public service with no message authentication. The 128-bit random topic (`NewTopicFrom`, `crypto/rand`; a short read is an
  error) is the only protection. The topic is persisted in the 0600 session file before the
  agent launches, reused on a mid-provision rerun, and cleared once the address is recorded
  (`provisionCloud`). With `--rendezvous=gitref` the address instead crosses the operator's private GitHub repository as the commit message of `refs/sortie/<topic>`, pushed with the VM's own Git credentials and deleted by the CLI after reading; launch preflight verifies private visibility with the launcher's GitHub token for every cloud profile. The launcher token stays local and the visibility check cannot establish VM push access. With `--rendezvous=tailnet` it is served by the VM over the operator's tailnet, which the VM joins with a Tailscale auth key from a Grok runtime secret (`TS_AUTHKEY`) that sortie never handles; the key stays on the VM until it expires. With `--rendezvous=boot` the topic is the first 16 bytes of `SHA-256(seed + agent ID)`, and the seed is 16 bytes from `crypto/rand`. The seed is stored in the repository's personal Grok environment, readable by Grok and by processes on its VMs. Another VM's topic also needs its random agent ID. From the topic, both sides derive the private and pre-shared key of a gate on the VM (`bootGateAddr`). A VM starts key-only SSH at boot only after the CLI dialled that gate and sent its listener's address. SSH can therefore open before the agent accepts, and `Resume` never prompts an agent whose last message contains `DECLINED` or cannot be read. See T2.
- **B5 CLI → operator's SSH server, or the machine an external provider made.** Host key verified
  against `~/.ssh/known_hosts`, handshake limited to the recorded key types; unknown, revoked, mismatched
  or no longer offered keys fail without retry (`knownHosts`, `handshake`). A session that records a `host_key` pins that key instead
  (`pinnedHostKey`); only a `provider` session may carry one, since `validate` refuses the field on
  any other backend (T9). Client offers the key file and ssh-agent keys
  (`auth`). The server then runs everything as the SSH user.
- **B6 CLI → cloud VM via tailcat.** The WireGuard node key in the tailcat address authenticates
  the server; the SSH host key is not checked (`dialTailcat`). Sound only if the address arrived
  authentically (T2). The VM's tailcat SSH server accepts only the prompt's public key; the client
  offers only the key-file signer. Both dial paths prefer ML-KEM-768/X25519 key exchange
  (`sshKeyExchanges`).
- **B7 CLI → machine filesystem.** Uploads go over SSH stdin, never argv, under `umask 077`, to a
  unique temp that is synced and renamed into place (`UploadCtx`, `uploadCmd`). Modes: `vars`,
  `microagent.toml`, `deploy_key`, `known_hosts`, `env` 0600; `setup.sh`, `run.sh`, `launch.sh`,
  `profile` 0700; binaries 0755, re-hashed on the machine after upload (`UploadVerifiedCtx`). All
  live under `~/.sortie/<id>` (`remote.SessionDir`). Values reach the scripts only through `vars`,
  each single-quoted by `remote.Quote`/`remote.Path` (`Vars.Render`).
- **B8 Machine → GitHub.** The checkout uses the deploy key through `core.sshCommand` under host
  alias `sortie-github` with `IdentitiesOnly=yes` and github.com's ed25519 host key pinned in the
  uploaded `known_hosts` (`internal/remote/setup.sh`, `github.HostKey`). `run.sh` exports that
  command as `GIT_SSH_COMMAND` so gauntlet's pushes use it. Without a deploy key the machine clones
  with whatever GitHub access it has (`internal/cli/run.go` `start` warning).
- **B9 Machine workload.** Gauntlet profile: gauntlet and microagent run as the SSH user beside the
  secrets (T3). Script profiles: `launch.sh` starts the profile in tmux session `sortie-<id>`,
  exports the env file's lines in a subshell before `exec`ing the profile (or passes the file path
  to `docker run --env-file`), tees output to `run.log`, and records `exit-code`. Built-in
  profiles escalate to root (T13); `rm` on a k0s session stops the worker and runs `k0s reset` on its data
  and kubelet directories, which stops its pod containers (iptables rules kube-proxy wrote stay
  until reboot; `internal/remote/profile_k0s.sh`, `docs/profiles/k0s.md`).
- **B10 Machine → local repo.** `pull` streams a bundle (2 GiB cap, `maxBundleBytes`; ends after
  15 minutes without progress, `pullTimeout`) into the local `.git` dir, and fetches it into
  `refs/remotes/sortie-<id>/*` without merging or moving a local branch (T7).
  `rm` saves `run.log` locally and refuses to wipe machine-only work without `--force` (§6).
- **B11 Build → binary.** `update` downloads the latest self-release, verifies it same-origin
  (T1), refuses a downgrade, refuses a symlinked target or `.prev`, keeps the replaced binary as
  `<binary>.prev`, and renames the new one into place (`update`, `refuseSymlinkDst`,
  `replaceFileAt`).
- **B12 Machine → third-party download hosts and registries.** Zig, k0s, nomad, Geekbench,
  tailcat (fetched by the cloud VM from GitHub, SHA-256 pinned in the prompt), and `--image`
  container images (T10, T13).
- **B13 CLI → external provider executable.** `sortie-provider-<NAME>` comes from a `PATH` lookup
  (`lookPath`, `execctx.Command` inherits the environment and gets its own process group) and runs
  as the operator. `provision` takes one JSON request on stdin (session ID, public key,
  `--provider-opt` values) and answers in NDJSON; `status`/`release` take the session's recorded
  handle as argv. Its report sets the machine's address and, optionally, the host key the session
  pins. The session file keeps only the provider name and handle (`Session.Provider`,
  `Session.Agent`), never an option value. See T15.

On the machine, `run.sh` and `launch.sh` claim a one-shot `running` marker with `noclobber` and skip
when `exit-code` exists, and `setup.sh`/`launch.sh` skip when the tmux session is live, so a replay
does not start the workload twice. The claim is synced, and a run that cannot enter its workdir
releases it: only a started workload holds it. These same-user files, which the workload can delete,
are idempotency guards, not isolation.

### Secrets flow

| Secret | Enters | Lives | Leaves |
|---|---|---|---|
| SSH private key, agent keys | Local disk, ssh-agent | Local; signers offered per connection (`auth`, `authFor`, `fileKeySigner`) | Never transmitted; the public half derived from the key file (`FileKeyPubAndErr`) enters the cloud prompt |
| GitHub token | Env or `gh auth token` (`TokenCtx`) | Local process memory | `Authorization` header to `api.github.com` only |
| Grok session key | `~/.grok/auth.json` (`grokToken`) | Local process memory | `Authorization` header to `api2.cursor.sh` only |
| microagent config | `MICROAGENT_CONFIG` or `~/.microagent/config.toml` | Uploaded 0600 to `~/.sortie/<id>/microagent.toml` (gauntlet profile) | Wiped by `rm` or non-cloud rollback; on cloud, gone when the VM is recycled |
| Deploy private key | Generated per session (`newDeployKey`, `crypto/rand`) | Uploaded 0600 to `~/.sortie/<id>/deploy_key`; public key registered on GitHub, ID in the session file | File wiped with the session dir; GitHub key deleted by `rm` or rollback |
| Env file values (join tokens, license keys) | `--env-file` | Uploaded 0600 to `~/.sortie/<id>/env`; exported to gauntlet's or the profile's environment; k0s copies its token to a 0600 token file in the session dir | Wiped with the session dir. sortie puts no value on argv, in the prompt, or in an error message (`parseEnvFile` names only line numbers); what a profile does with a value is the profile's choice (T14) |
| ntfy topic | `NewTopicFrom` per cloud launch, or `bootTopicFor` from the seed and agent ID with `--rendezvous=boot` | Session file (0600) until the address is recorded; prompt; ntfy.sh. For `boot`, the seed stays in the Grok environment and its snapshots | Not reused after the address is recorded. A derived topic can be recomputed while the seed and agent ID are known |
| Rendezvous listener key and address | Generated per cloud launch (`listenTailcat`) | Process memory; the address also in the prompt and, for `boot`, on the VM | Ends with the launch |
| tailcat address | Report to the listener, ntfy message, gitref commit message or tailnet response | Session file `Addr` | Session file removed by `rm` |
| Provider options (`--provider-opt`) | `run` argv | Process memory; handed to the provider on `provision` stdin | Not written to the session file, the prompt, or the machine; visible to same-user processes through the sortie argv (T15) |
| Pinned session host key | The provider's NDJSON report | Session file `HostKey` | Session file removed by `rm`; not secret |

The deploy key is the only secret rotated by this code (fresh per session). Session IDs are UTC
timestamps (`NewID`), locators, not secrets.

## 4. Assets and impact

| Asset | Where | Impact if compromised |
|---|---|---|
| SSH private key, agent keys | `internal/vm/vm.go` `KeyPath`, `auth` | Access to every server that authorizes the key |
| GitHub token | `internal/github/github.go` `TokenCtx` | API control as the user, including deploy keys on repos they administer |
| Grok session key | `~/.grok/auth.json`, `internal/backend/grok.go` `grokToken` | Cloud-agent control and quota under the user's provider account |
| microagent config | `internal/cli/run.go` `install` | Its credentials are usable from the machine for the session's lifetime (T3, T4) |
| Deploy key and its GitHub registration | `internal/cli/run.go` `newDeployKey`, `install`; `Session.DeployKeyID` | Push access to one repo until deleted (T5) |
| Env file values | `internal/cli/profile.go` `launchProfile` | Cluster join tokens grant node membership in the operator's cluster; license keys (T3, T14) |
| sortie binary and release cache | `internal/cli/update.go`; `internal/github/github.go` `FetchRelease` (cache dirs 0700) | Code execution on next invocation (T1) |
| Local repo, unpushed and unpulled work | `internal/cli/cmds.go` `pull`, `drain` | Loss or tampering of the operator's code |
| The machine itself | ssh backend: the operator's server; cloud: a disposable VM | Root via script profiles and `--image` (T13) |
| Remote compute and quota | Grok and agy plan limits | Exhaustion blocks launches; a held agent keeps a slot |
| Session state | `internal/session/session.go` | Misdirected dial, wipe, and deploy-key deletion (T9) |
| Grok per-repo boot environment | `internal/backend/grokenv.go` `prepareGrokEnv` | A legacy snapshot can start tailcat on later VMs of that repo for a stale topic. With `--rendezvous=boot` it holds a topic seed per key (T2) until `system prune-boot` or 90 days without renewal |
| External provider executable | `internal/backend/provider.go` `lookPath`, `Provision` | Runs as the operator with the caller's environment and chooses the machine, its address, and its pinned host key (T15) |
| Vendor credentials passed as `--provider-opt` | sortie argv, provider `provision` stdin | Provider account control under the operator's account (T15) |

## 5. Threats per boundary (STRIDE)

Packet-level and dependency-CVE classes are out of scope (deps-review).

- **B2 GitHub (T1).** Tampering: the same-origin checksum gives consistency, not authenticity.
  Elevation: `update` turns a bad release into the local executable. Spoofing of
  `api.github.com` is left to TLS.
- **B3/B4 cloud launch (T2, T6).** Spoofing: anyone holding the listener's address or the topic can
  send a lone `tailcat=tc...` before the VM does. Disclosure: both are visible to the provider, the
  topic and address to ntfy.sh when it is used, and on agy to local processes that can read the `agy` argv. The tailcat block's shared
  `/tmp/sortie-tailcat-<topic>.lock` and `.current` names on the VM carry the topic. Tampering: a
  legacy boot terminal captured in a Grok snapshot can run at boot of later VMs for that
  repo with no agent turn involved. Repudiation and availability: `Resume` deliberately re-opens a
  finished agent while local probes still see the run, extending the VM's lifetime (T3, T4).
- **B5 operator's SSH server, provider machine (T8, T9, T13, T15).** Spoofing is mitigated by
  `known_hosts`, or by a `host_key` the session pins, which replaces that check; the residual is a
  key recorded wrongly once or supplied by the provider. After connect, the server runs the
  operator's commands as the SSH user, and script profiles take root through `sudo -n`.
- **B6 tailcat (T2, T8).** Spoofing resistance rests on address secrecy. A server reached this
  way learns the file key's public half and receives a session signed by it.
- **B7/B9 machine filesystem and workload (T3, T4, T10, T13).** Disclosure: secrets readable by
  any same-user process; with `--image` the privileged container sees the session dir. Tampering:
  the workload can rewrite the session dir, the shared caches under `~/.sortie/`, and the
  `running`/`exit-code` markers. In the no-image path of `launch.sh`, env-file keys are exported in
  a subshell after the profile command is fixed in its positional parameters, so no key (`D`,
  `ARGS`, `PATH`) changes which file runs or its arguments (`TestLaunchEnvCannotRedirect`). DoS:
  the workload can fill the disk, hold tmux, or skip the release file.
- **B8 GitHub push path (T5).** Elevation: anything on the machine that reads `deploy_key` can push
  to the repo until the key is deleted. Repudiation: pushes are attributable to the key title
  `sortie <id>`, not to a person.
- **B10 return path (T7).** Tampering: crafted objects and refs reach local git. Disclosure: the
  saved `run.log` is the one deliberate local copy of remote output (0600), and for script
  profiles it holds whatever the profile printed.
- **B12 third-party downloads (T10, T13).** Tampering at the vendor or registry, or of a shared
  cache, executes on the machine, as root for k0s, nomad, and `--image`.
- **B13 external provider (T15).** Spoofing: `PATH` order decides which executable answers, and
  nothing authenticates its report; a `host_key` it supplies is pinned as given. Elevation: it runs
  with the caller's environment and names any address for the session. Disclosure: the session ID,
  the public key (an agent key's half when no key file is usable), and `--provider-opt` values reach
  it. Tampering: its handle, address, and key are the session's dial target, bounded only by shape.
  Repudiation: the session records the provider's name, not which binary ran or what it was asked.
  Availability: `release` needs the same executable, so a provider gone from `PATH` strands its
  machine.
- **Local state (T9, T12).** Tampering: session fields drive dial targets, remote paths, and
  deploy-key deletion. `validate` checks every field a command acts on; a same-user writer can
  still supply internally consistent wrong values.
- **Availability (T11).** See the bounds in §6. No client-side quota on sessions or launches (A4).

## 6. Mitigations mapping

| Control | Covers | Evidence |
|---|---|---|
| ssh-backend host key verified against `~/.ssh/known_hosts`, only recorded key types negotiated (host certificates for a `@cert-authority` line), an unknown, revoked, mismatched or no longer offered key is a permanent error; a session `host_key` replaces this check for a `provider` session only | Spoofing on B5 | `internal/vm/vm.go` `knownHosts`, `dialSSH`; `internal/vm/vm_test.go` `TestUnknownHostKeyFailsFast`; `internal/vm/dial_permanent_test.go` `TestRejectedHostKeyFailsFast` |
| Pinned session host key: canonical `<type> <base64>` only (no options, comment, or trailing data), handshake limited to that key's type (RSA also its SHA-2 variants), a mismatch is `errHostKey` and never retried; it replaces `known_hosts` for a `provider` session, and `validate` refuses it on every other backend | Server substitution on an ephemeral provider machine; dialing the right host for a provider session; a crafted ssh-backend file skipping `known_hosts` | `internal/vm/vm.go` `pinnedHostKey`, `dial`; `internal/vm/hostkey_test.go`; `internal/session/session.go` `ValidHostKey`, `validate`; `internal/session/hostkey_backend_test.go` `TestHostKeyOnSSHBackendRefused` |
| Provider name restricted to 63 lowercase letters, digits, and hyphens, folded like a backend name; it selects only `sortie-provider-<name>` on `PATH`, never a path or flag | Path or flag injection through `--provider`, `SORTIE_PROVIDER`, or a session file | `internal/session/session.go` `ValidProviderName`; `internal/backend/provider.go` `ProviderBinary`, `Register`; `internal/cli/cli.go` `parseRunFlags` |
| Provider `provision` is a no-op once the session records the handle and address, so a retried or replayed launch cannot ask the plugin for a second machine and orphan the first; a protocol violation is reported beside the plugin's exit status instead of being hidden by it | Duplicate machines and lost diagnostics on B13 (T15) | `internal/backend/provider.go` `Provision`; `internal/backend/provider_test.go` `TestProviderProvisionRerunConverges`, `TestProviderProvisionReplayKeepsSessionID`; `internal/backend/provider_protocol_error_test.go` |
| Provider output validated before use: handle bounded, UTF-8, no control character, no leading `-`, no space, `/`, `@`, `;`; conflicting handles refused; address through `parseHost` with `user@` refused; `host_key` canonical; stdout 1 MiB and one line 64 KiB, 256 KiB of stderr logged and the rest discarded, single-lined and home-redacted; `status`/`release` take the validated session handle | Crafted provider output reaching dial, argv, or a log line | `internal/backend/provider.go` `Provision`, `validProviderHandle`, `parseProviderAddr`, `providerStderr`; `internal/session/session.go` `validate` |
| update serializes concurrent self-updates of one install directory with an `flock` the kernel drops when the process dies (Windows refuses self-update before locking) | Two `update`s racing the binary replace (T1) | `internal/cli/updatelock_unix.go` `lockInstallDir`; `internal/cli/update.go` `update` |
| ML-KEM-768/X25519 preferred key exchange on both SSH dial paths, classical fallback kept | Record-now-decrypt-later on B5, B6 | `internal/vm/vm.go` `sshKeyExchanges`; `internal/vm/kex_test.go` |
| Transport-split key offering: tailcat gets the file-key signer only, ssh gets file plus agent, an unknown transport is an error; `validate` refuses backend/transport pairs a backend never provisions | Agent-key disclosure to a cloud VM; wrong-kind dial from a crafted session file | `internal/vm/vm.go` `authFor`, `fileKeySigner`, `auth`; `internal/session/session.go` `validTransportForBackend`; `internal/vm/transport_auth_test.go`, `internal/session/transport_backend_test.go` |
| Cloud VM authorizes the public half derived from the private key, never a sibling `.pub` | Mismatched key provisioning a VM nobody can reach | `internal/vm/vm.go` `FileKeyPubAndErr`; `internal/cli/run.go` `prepare` |
| Prompt pieces validated before splicing into shell: `validPubkey`, `validPromptBase` (https, no userinfo, query, fragment, or shell characters; http only to loopback for tests), `validPromptTopic`; `--message` checked by `ValidateMessage` and kept out of shell blocks | Shell injection on the VM through the prompt | `internal/backend/cloud.go` |
| tailcat pinned by version and SHA-256 and checked on the VM before running; saved fixed-region server key under a restart loop, so a restarted server keeps the recorded address; an agent whose client never touched `~/.sortie-connected` ends its turn after `orphanAfter` (20 min) | Tunnel binary tampering on B6; quota held by an abandoned launch | `internal/backend/cloud.go` `tailcatVersion`, `tailcatSHA256`, `tailcatBlockValidated`, `cloudPrompt`, `ConnectedFile`, `orphanAfter`; `internal/cli/run.go` `start` |
| 128-bit topic from `crypto/rand`, short read is an error; conflicting addresses in one poll refused at once; poll body and message count capped; poll redirects held to the initial host and scheme; agent liveness checked during the wait | Address guessing and lazy spoofing on B4 (lone first report remains, T2) | `internal/ntfy/ntfy.go` `NewTopicFrom`, `poll`, `pollClient`, `ErrConflict`; `internal/ntfy/topic_shortread_test.go`, `conflict_test.go`; `internal/backend/cloud.go` `provisionCloud` |
| Session bootstrap stays in the prompt. Shared environment updates strip legacy terminals under a per-repo lock | A snapshot could otherwise send a later VM's address to a stale topic | `internal/backend/grokenv.go` `prepareGrokEnv`, `acquireGrokEnvLock` |
| Grok and GitHub mutating calls get one attempt; reads retry. `DELETE /repos/*/keys/*` retries (404 counts as gone). Grok `Release` reads status first, and `Unknown` fails closed | Duplicate agents or keys from retried mutations; stranded VMs | `internal/backend/grok.go` `rpcReadOnly`, `rpcAttempts`, `StatusErr`; `internal/github/github.go` `api`, `retrySafeDelete` |
| Secrets only over SSH stdin at 0600 under `umask 077`, synced before rename; never in the prompt, argv, or a log line from sortie; GitHub and Grok tokens never uploaded | Disclosure on B3, B7 | `internal/cli/run.go` `install`; `internal/cli/profile.go` `launchProfile`, `parseEnvFile`; `internal/vm/vm.go` `UploadCtx`, `uploadCmd`; `internal/cli/profile_test.go` `TestCheckEnvFile` |
| Profile and env files read no-follow, regular file only, capped at 1 MiB, before any machine starts; profile file must start with `#!`; env file must be LF lines of comments, blanks, or `NAME=VALUE` with a shell variable name (the last assignment of a key wins) | Late failure after provisioning; a symlink substituting another file; env lines `launch.sh` and docker would read differently | `internal/cli/profile.go` `readProfile`, `readLocalFile`, `parseEnvFile`, `checkEnvKey` |
| `--image` restricted to `^[A-Za-z0-9][A-Za-z0-9._/:@+-]{0,254}$` at parse and at session load | Image value read as a docker flag | `internal/session/session.go` `ValidImage`, `validate`; `internal/cli/cli.go` `parseRunFlags`; `internal/remote/launch_test.go` `TestLaunchImage` |
| Pinned profile downloads use SHA-256 constants before first use. Paseo uses the current release checksum; https-only curl with https-only redirects; the bench download counted only on HTTP 200 and exactly the pinned 20,873,516 bytes, so an error page or a cut transfer is never a rate; nomad HCL values and k0s kubelet values restricted to safe characters; nomad HTTP API bound and advertised on 127.0.0.1; k0s data and kubelet dirs separate from a default install, and `k0s reset` on `rm`; ghrunner jobs in rootless Podman (crun, seccomp, no effective capabilities) as an unprivileged user, ephemeral by default (`GH_RUNNER_EPHEMERAL=0` keeps taking jobs), token on no argv and in no job's environment (only `config.sh`'s), job-started hook mounting read-only and clearing the runner home outside `_work` and the workspace between jobs; `bench` raises `vm.max_map_count` for Geekbench and restores it; `blender` downloads nothing and runs with `--disable-autoexec` | Tampered downloads in transit; config injection through env values | `internal/remote/profile_k0s.sh`, `profile_nomad.sh`, `profile_ghrunner.sh`, `profile_bench.py` `curl_fields`, `DOWNLOAD_BYTES`; `internal/remote/profile_ghrunner_test.go`; `internal/remote/profile_bench_test.go` `TestBenchProfileHTTPSRefusesNonAsset` |
| Release downloads SHA-256-checked against the release checksum file; URLs https on GitHub hosts at every hop; tag confined to one path component; repo path escaped; 512 MiB asset and 16 MiB checksum caps; cache reused only when its hash matches; cache dirs 0700, two newest tags kept | Corruption, redirect to non-GitHub hosts, path escape (consistency, not authenticity: T1) | `internal/github/github.go` `FetchRelease`, `FetchLatest`, `urlAllowed`, `safeParsedDownloadURL`, `assetClient`, `validReleaseTag`, `repoEscaped`, `pruneReleaseCache` |
| github.com host key pinned for the deploy-key alias, `IdentitiesOnly=yes` | MITM on B8 from a hostile VM network | `internal/github/github.go` `HostKey`; `internal/remote/setup.sh` |
| Fresh deploy key per session; lost-create reconcile; delete by ID plus sweep by title on `rm` and rollback; `ls` KEY column | B8 blast radius (lifetime risk remains, T5) | `internal/cli/run.go` `start`, `rollback`; `internal/cli/cmds.go` `removeOne`, `list`; `internal/github/github.go` |
| `pull` fetches the bundle only into `refs/remotes/sortie-<id>/*`, never merges or moves a local branch, and git refuses a bundle that does not connect to local history | A hostile machine changing the operator's branches or checkout, or leaving refs with missing objects (T7 residual remains) | `internal/cli/cmds.go` `pull` |
| Remote `vars` values single-quoted; tmux targets quoted against zsh `=` expansion; remote paths through `remote.Path` | Shell injection through repo, branch, args, image | `internal/remote/remote.go` `Render`, `Quote`, `Path`; `internal/cli/cli.go` `tmuxTarget`, `qSessionDir` |
| Session validation: known backend and profile; no checkout or deploy-key fields on non-gauntlet sessions; non-negative deploy-key ID; no control or invisible characters in fields; `tmux_dir` only on agy and absolute; base is 7..64 hex; topic in `NewTopicFrom` shape; repo `owner/name` charset; branch via `gitrepo.ValidBranch` (which refuses invalid UTF-8, which session JSON cannot hold); canonical ssh `host:port` or tailcat address shape; a present `Workdir` equal to the exact provisioned path (`/workspace` for grok, `~/.sortie/<id>/<repo-name>` for agy and ssh), and `setup.sh` refuses any other `WORKDIR` before its `rm -rf` | Crafted session file reaching dial, shell, or `rm -rf` sinks (T9 residual: same-user consistent values) | `internal/session/session.go` `validate`; `internal/session/workdir_validate_test.go`, `validate_fields_test.go`; `internal/remote/setup.sh` |
| Session store: state dir created and chmodded 0700 on every save (`Save` and `SaveNew` both go through `update` and `create`); files 0600 via fsynced temp and rename or `Link`; `SaveNew` refuses an existing ID; 1 MiB size cap on write and load; unix `openSessionFile` refuses symlinks, non-regular files, modes wider than 0600, and other owners; `Load` refuses unknown keys, trailing data, ID mismatch, and invalid UTF-8 | Other-local-user tampering and disclosure; same-second launch collisions | `internal/session/session.go` `create`, `update`, `Save`, `SaveNew`, `Load`; `internal/session/fileguard_unix.go`; `internal/session/savenew_chmod_test.go`, `load_guard_test.go` |
| Session resolution without an ID stays in the current repo, also when git cannot name it, or picks the only session outside a repo | Wrong-session destructive actions | `internal/session/session.go` `Resolve`; `internal/cli/cli.go` `enclosingRepo` |
| `rm` saves `run.log` (fsynced temp renamed over `logs/ID.log`, 0600 in a 0700 dir, only the last 256 MiB of a longer log, a failed or empty transfer never truncates a saved copy); refuses to wipe machine-only work without `--force`; under `--force` writes a fsynced `ID.dropped` record first and fails closed if it cannot; refuses to release a cloud `shell` session without `--force`; a rerun over a wiped dir converges | Data loss on B7, B10 | `internal/cli/cmds.go` `removeOne`, `drain`, `saveRunLog`, `writeDroppedWorkAt`, `ensureLogDir`, `sessionGone` |
| Failed or interrupted launch rolls back on a fresh 2-minute context: wipe (non-cloud), release, delete key, sweep by title, forget the session; a failed step keeps the session for `rm` | Orphaned machines and keys after a failed launch | `internal/cli/run.go` `start`, `rollback` |
| Local git hardened against a crafted repo config: static `-c` pins for command-naming keys, `fetch.bundleURI` and `core.unsetenvvars`, with which Git for Windows would hide the pins from Git LFS; `ext::` and `git://` refused, and a misspelt helper not autocorrected to `ext`; a pin for each filter, diff textconv and command, merge driver, Git LFS extension, transfer (path and arguments) and storage directory, config hook, alias and remote helper given as a path that the repo sets, except the filter command `git-lfs filter-process` (with or without `--skip`), which runs the installed Git LFS, and including Git LFS keys hidden in another key's value or section name, which Git LFS before 3.8.1 reads; no cookies saved to a file and no attributes read from a file it names, while the user's own attributes file is read; a remote whose upload-pack command it names is refused; git before 2.31 refused where a section name with `=` needs `GIT_CONFIG_COUNT`; no lazy fetch except by `fetch`, which stays local if the repo names a proxy or `http.curloptResolve`, and otherwise logs in with the user's own `core.sshCommand` and credential helper, the helper only if the repo sets no `http.extraHeader`, `http.sslVerify`, `http.sslCAInfo`, `http.sslCAPath`, `trace2` key or `credential` key other than `username` and `useHttpPath` (`GIT_NO_LAZY_FETCH`: git 2.45, 2.44.1, 2.43.4, 2.42.2, 2.41.1, 2.40.2 and 2.39.4; `GIT_ALLOW_PROTOCOL` for older git); `GIT_CONFIG`, `GIT_CONFIG_COUNT`, `GIT_CONFIG_KEY_*`, `GIT_CONFIG_VALUE_*` and `GIT_CONFIG_PARAMETERS` stripped from the environment. For interactive use, `scripts/sortie-git-safe.sh` pins the same keys, turns the user's credential helper and `core.sshCommand` off, keeps `credential.sanitizePrompt` on so a URL cannot forge the login prompt, and also pins pager, signature program, `core.gitProxy`, editor, rebase instruction format, diff and merge tool, patch suffix given as a path, signing key, trailer, archive, submodule update, help viewer, browser, web server, `git svn` and mail commands. It refuses a repo that sets `remote.<name>.uploadpack` or `receivepack`, `gc.recentObjectsHook`, `sendemail.smtpServerOption`, `include` or `includeIf`, a proxy or `http.curloptResolve`, the server, port or TLS settings of `git send-email` or `git imap-send`, or `core.worktree` to a directory outside the repo, and with git before 2.31 every repo that needs a pin. It leaves lazy fetches on. Neither pins submodule configs: sortie's own calls, and the wrapper's `status`, `diff`, `log`, `show`, `fetch` and `pull` by default, do not enter submodules; the wrapper's other commands, such as `checkout` and `add`, run their filters | Code execution, a file overwritten or deleted, or a login sent to a proxy or mail server the repo names, from `.git/config` while inspecting a checkout | `internal/gitrepo/gitrepo.go` `safeGitConfig`, `driverOverrides`, `noFetch`, `fetchLocal`, `GitCtx`; `internal/gitrepo/gitenviron.go`; `internal/gitrepo/command_pins_test.go`, `internal/gitrepo/driver_eq_test.go`, `internal/gitrepo/gitsafe_script_test.go` |
| Bounds: short SSH probes (`OutputCtx`) 2 minutes; uploads 2 minutes without progress; release and Nomad downloads 1 minute without progress; no total limit on a transfer that keeps moving, nor on remote hashing, `rm`'s work check or the work after an upload's last byte (keepalive and caller only); captured SSH output shares a 32 MiB budget; the keepalive closes a connection after three misses with nothing received; cancelling `RunCtx` closes the connection; preflight and each machine start, `setup.sh` and profile launch included, 15 minutes for `shell` and 1 hour otherwise (`launchLimit`); bundle 2 GiB; log salvage 256 MiB; work-check listing 4096 lines (over the cap fails closed); `git` 32 MiB, `gh auth token` 64 KiB, `tmux` 1 MiB; local child process groups killed on cancel (unix) with a 5 s pipe wait bound; `ls` probes on at most 8 workers, 1 minute each, and never dials solely to refresh versions (recorded versions shown; a running machine's versions refresh only beside its status probe, bounded by `versionProbeTimeout` 20 s); `wait` gives up after `waitMisses` failed polls; GitHub connections 30 seconds to set up; HTTP timeouts and bounded retries (5 attempts) | T11 | `internal/vm/vm.go` `runCtxTimeout`, `uploadStall`, `keepaliveMisses`, `boundedRunBytes`; `internal/stall`; `internal/github/github.go` `assetStall`, `connectTimeout`; `internal/cli/nomad.go`; `internal/cli/cmds.go` `list`, `refreshVersionsOn`, `versionProbeTimeout`, `probeTimeout`, `listProbes`; `internal/cli/run.go` `launchLimit`; `internal/execctx`; `internal/retry/retry.go` `Network` |
| Shareable output: errors single-lined and home-collapsed; `ls` shows no args; `doctor` shows paths via `DisplayPath`; the topic and peer addresses are not echoed in the conflict error; a text-mode usage error names no unknown flag (under `-o json` the message is the flag package's own error line); the `bench` report and its errors collapse `$HOME` to `~` before it is saved or shared | Terminal-escape forging; personal data and secrets in pasted output | `internal/textbound` `SingleLine`, `DisplayPath`, `RedactHome`; `internal/cli/cli.go` `Main`, `parseRunFlags`; `internal/cli/cmds.go` `list`; `internal/remote/profile_bench.py` `redact_home`; `internal/remote/profile_bench_test.go` `TestBenchRedactHome` |
| Release workflow: `contents: read` at workflow level, `contents: write` only in the publish and provenance jobs, checkout without persisted credentials, `sha256sum -c checksums.txt` before publish, SLSA provenance for every asset, SBOM | CI credential exposure; half-published or mismatched assets (client-side T1 unchanged) | `.github/workflows/release.yml`; `scripts/make-sbom.py`; `Makefile` `release` |

Single points of failure: TLS to GitHub carries release authenticity and checksum integrity (T1);
the default rendezvous relies on the listener's secret address for cloud-server authenticity (T2); the SSH user's account on the machine
carries every secret placed there (T3); `~/.ssh/known_hosts`, or a provider's reported host key,
carries SSH-peer authenticity (B5, T15); an external provider's `PATH` lookup decides which
machine a session is built on (T15).

## 7. Load-bearing documentation claims

Other files depend on these statements; each is checked by the code or test named.

- T2: with a topic-based channel, the topic is the only secret guarding the address report, and a short entropy read is an
  error, not a guessable topic. Cited by `internal/ntfy/topic_shortread_test.go`.
- §6 session store row: the state dir is chmodded 0700 on every save, `SaveNew` included. Cited
  by `internal/session/savenew_chmod_test.go`.
- T1, T2, T3, T7, T8, T9, T11, T13 and T15 are cited by `SECURITY.md`.
- Secrets reach the machine only over SSH, never the prompt, argv, or a log line; the GitHub
  token goes only to `api.github.com`; only the derived public key goes to a cloud backend
  (`AGENTS.md` Rules; §3 secrets flow).
- A `provider` session that records a `host_key` is verified against it instead of
  `~/.ssh/known_hosts`, and a file naming any other backend is refused
  (`docs/project/architecture.md` external providers). Cited by `internal/vm/hostkey_test.go` and
  `internal/session/hostkey_backend_test.go`.
- The provider's `provision` request carries the session ID, the public key, and the option values on
  stdin, and the session record has no field for an option value (`docs/project/architecture.md` external
  providers). Cited by `internal/backend/provider_test.go` `TestProviderLifecycle`.

## 8. Abuse cases

The operator is the only authenticated principal. Abusers: a malicious repo or workload, a deviating
cloud agent, a compromised or fake machine, a compromised vendor or registry, and the operator's
own flags.

- **A1 Malicious repo or workload on the machine.** gauntlet and microagent work in the clone as
  the SSH user, with `deploy_key` and `microagent.toml` in the parent session dir. Repo content, or
  prompt injection into the agents, that reads them gains push access and the config's
  credentials. A script profile's workload (a cluster agent running pods, a custom script)
  likewise reads the `env` file and the session dir. `build.zig.zon` steers a toolchain download
  (T3, T10).
- **A2 Fake or compromised machine.** A server reached through a spoofed tailcat address (offered
  the file-key signer) or a compromised ssh-backend server (offered file and agent keys) sees every
  command typed into the session and answers `exit-code`, logs, and bundles arbitrarily, including
  never creating the release file (T2, T7, T8).
- **A3 Deviating cloud agent.** The prompt is prose to an LLM: an agent can skip the checksum, run
  a different server, post a wrong address, write `~/.profile` that `run.sh` sources, or keep its
  turn open past release. Detection is indirect (address timeout, status checks in
  `provisionCloud`). `Resume` re-opens a finished turn while local probes see the run, so a workload that keeps the run
  state alive holds its VM.
- **A4 Quota exhaustion.** Nothing caps local sessions or parallel launches; each run holds a Grok
  or agy slot until release, and the provider's refusal is the first signal.
- **A5 Operator self-harm with `--force`/`--all`.** `rm --force` on an unreachable machine deletes
  the deploy key and forgets the session but cannot wipe the machine (T4); `rm --all` repeats this
  for every session. The `.dropped` record names what went unchecked.
- **A6 Compromised vendor, registry, or shared cache.** A replaced k0s, nomad, or Geekbench
  artifact upstream fails its SHA-256 check on first download, but a binary planted in
  `~/.sortie/<tool>/<version>` by anything running as the SSH user runs on the next launch, as root
  for the cluster agents. An `--image` tag the registry repoints runs privileged (T10, T13).
- **A7 Shadowed provider executable or hostile provider.** `--backend=provider` runs whichever
  `sortie-provider-<name>` comes first on `PATH`, with the caller's environment, and dials the
  address and pinned key it prints. Anything that can write earlier in `PATH`, or redirect
  `SORTIE_PROVIDER`, receives the session ID, the public key, and the option values, and becomes
  the machine that receives the uploaded secrets; nothing in sortie tells two providers apart
  (T15).

## 9. Response readiness

- **Audit trail.** No security audit log. Progress goes to stderr (`internal/cli/cli.go` `step`).
  Durable artifacts: session JSON, the `run.log` saved by `rm`, the `ID.dropped` record a `--force`
  `rm` writes, and provider-side records. Deploy-key creation and deletion is inferable from
  session state and GitHub, not from a dedicated log. Which provider binary ran, and the options it
  received, leave no local record beyond the provider name in the session file (T15).
- **Disclosure path.** `SECURITY.md` records scope and support policy and states that no
  disclosure contact is published; maintainers must still designate one.
- **Fix path.** Tag, release workflow, GitHub release with checksums, consumed by `update`; no
  other documented report-to-fix process.
- **Ownership and cadence.** Not named in the repository.

## 10. Maintenance

Re-verify the affected rows when any of these change:

- backends or their launch path (`internal/backend/`), including Grok RPC methods and the boot
  environment (`grokenv.go`);
- outbound endpoints, env vars, `run` flags, or the global `-o`/`--output` and the schema document
  (`internal/cli/cli.go` `parseRunFlags`, `usage`; `internal/cli/output.go`;
  `internal/cli/schema.go`);
- the address flow (`internal/backend/rendezvous*.go`, `internal/backend/grok_boot.go`, `internal/ntfy`,
  `internal/backend/cloud.go`);
- release and `update` mechanics (`internal/github`, `internal/cli/update.go`,
  `.github/workflows/release.yml`);
- remote scripts and profiles (`internal/remote/*.sh`, `profile_*.py`, `remote.go`): every new
  profile gets a T10 and T13 review of its downloads, privileges, and env handling;
- session validation and storage (`internal/session`), including the `provider` and `host_key`
  fields and what `validate` accepts per backend;
- external provider binaries and their protocol (`internal/backend/provider.go`,
  `docs/project/architecture.md` external providers), and `PATH` resolution of `sortie-provider-<NAME>`;
- secret uploads (`internal/cli/run.go` `install`, `internal/cli/profile.go` `launchProfile`);
- remote-run and subprocess bounds (`internal/vm/vm.go`, `internal/cli/cmds.go` constants,
  `internal/execctx`);
- local git hardening (`internal/gitrepo`, `scripts/sortie-git-safe.sh`).
