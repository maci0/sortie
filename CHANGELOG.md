# Changelog

Sortie follows [Semantic Versioning](https://semver.org/). Minor 0.x releases may break interfaces. List every released interface break under “Breaking”. Record changes under `## Unreleased`. The release commit renames that section to match the embedded version and `vX.Y.Z` tag. `.github/workflows/release.yml` refuses tags without a matching section.

## Unreleased

### New Features

- `sortie service install --git-login` and `sortie keepalive --no-turn --git-login` renew the GitHub login of Grok VMs by themselves whenever it has expired. Each renewal starts a short agent turn, so it is off by default ([GitHub login](docs/backend/grok.md#github-login)). by @ywy50
- Gauntlet reviews support `--gauntlet-agent=agy` and Compose `gauntlet_agent: agy` with manual worker sign-in and one Gemini Neon review loop that stops dispatch at 85% used or unknown quota. Microagent remains the default.

## 0.53.1

### New Features

- `sortie audit --by actor|command|session|day` turns the audit log into statistics: commands, failures, launched and removed sessions, and time spent ([audit log](docs/sessions/audit.md#statistics)). by @maci0

### Bug Fixes

- Fixed the audit log leaving out what `compose`, `batch`, `reconcile`, `run --replicas` and `run --rm` did to each session. by @maci0

Full Changelog: https://github.com/maci0/sortie/compare/v0.53.0...v0.53.1

## 0.53.0

### New Features

- Sortie keeps an audit log of every command: who ran it, when, from where, how long it took, how it ended, which sessions it used and what it did to them. `sortie audit` lists it, and `sortie audit ID` shows everything that happened to one session. Values that can hold secrets, such as environment values and the arguments of remote commands, are left out ([audit log](docs/sessions/audit.md)). by @maci0

### Improvements

- `sortie system df` counts the audit log. by @maci0

Full Changelog: https://github.com/maci0/sortie/compare/v0.52.0...v0.53.0

## 0.52.0

### New Features

- The `relay` profile connects machines that cannot reach each other directly, through a WireGuard hub or a Tailscale peer relay. `scripts/relay-join.sh` connects running sessions to it ([relay](docs/profiles/relay.md)). by @maci0
- Compose manifests take a top-level `relay` block, which starts a relay first and connects every service to it. Services accept `provider_opts` ([relay](docs/profiles/relay.md#compose)). by @maci0
- `scripts/sortie-provider-ec2.sh` is an external provider that starts one tagged EC2 instance per session, limits its lifetime and deletes it with the session ([EC2](docs/backend/ec2.md)). by @maci0
- `sortie service install` keeps `--no-hold` Grok VMs awake in the background, so no `sortie keepalive` has to be left running: as a systemd user service on Linux, a launchd agent on macOS and a scheduled task on Windows. It picks up new sessions by itself, or covers only the ones you name ([keepalive service](docs/backend/grok.md#keepalive-service)). by @maci0

Full Changelog: https://github.com/maci0/sortie/compare/v0.51.0...v0.52.0

## 0.51.0

### Added

- The `gust` profile prepares Linux x86-64 workers for Gust with a Bubblewrap check and optional swap, and prints the command that adds the worker.

### Fixed

- `sortie git-login` no longer ends a turn that `keepalive` or `resume` started after the renewal's own turn had ended by itself.
- A second `sortie git-login` on the same VM says to try again in a minute. It used to advise `sortie pause`, which would have cut off the first.

## 0.50.0

Version 0.49.0 was tagged but never published. Its changes are part of this release and listed again here.

### Added

- `sortie libvirt` shows guest CPU topology, boot time, NIC details and RunPod hardware and rates in virt-manager. `virsh` gains fleet and per-CPU statistics, session metadata, richer memory and disk counters, and guest clock, load and time zone readings. Interface statistics now distinguish Tailscale traffic and `domstats` honors group filters.
- `sortie timeline` draws when sessions launched, ran and ended, how long each launch took, and how many were ready at once. It covers the last 24 hours, `--since DUR`, or one session. Redirected output is a table of start times and durations.
- `sortie git-login [ID...]` renews the GitHub login of Grok VMs, which expires after an hour on a VM kept awake without agent turns. `sortie exec --git-login` does it before the command. Git on the VM is asked first, so a login that still works costs nothing. Grok replaces an expired login only when an agent turn starts, so Sortie starts one and ends it once GitHub accepts the new login. Nothing is renewed unless one of the two is used.
- On the project page, pointing at, focusing or tapping one of the four flight commands flies the craft to that part of its loop. Copying the last install command sends a craft off the runway.
- `sortie libvirt --ui` launches `virt-manager` connected to the served URI, or attaches to an already-running `sortie libvirt`.

### Fixed

- `sortie libvirt` reads IPv4/IPv6 addresses from `/proc/net` when `ip` is absent (such as on Grok VMs), exposes `tailscale0` as a NIC and in descriptions when present, shows a non-secret `tailcat:` endpoint ID, detects the guest emulator, UEFI firmware, and NIC driver model, reports snapshots and autostart as unsupported so `virt-manager` disables those controls, and omits the trailing `in` from descriptions with no checkout directory.

## 0.49.0

### Added

- `sortie libvirt --ui` launches `virt-manager` connected to the served URI, or attaches to an already-running `sortie libvirt`.

### Fixed

- `sortie libvirt` reads IPv4/IPv6 addresses from `/proc/net` when `ip` is absent (such as on Grok VMs), exposes `tailscale0` as a NIC and in descriptions when present, shows a non-secret `tailcat:` endpoint ID, detects the guest emulator, UEFI firmware, and NIC driver model, reports snapshots and autostart as unsupported so `virt-manager` disables those controls, and omits the trailing `in` from descriptions with no checkout directory.

## 0.48.0

### Added

- `stats --watch` draws a CPU history per session and meters for memory and disk that turn yellow from 85% and red from 95%. Watching one session adds charts of its CPU and memory use.

### Changed

- `stats --watch` shows traffic per second next to the byte counters. At 80 columns, `stats --watch --all` shows the CPU history instead of the received bytes. `no data` moves from its own column to `RAM`.

## 0.47.0

### Changed

- Text output only; `-o json` fields are unchanged. Listings share one table style: right-aligned numbers with commas in thousands, sizes such as `1.5 GiB`, ages such as `4h54m`, times to the second, and no columns without values. On a terminal, headings are bold, states are colored, and `ls`, `gpus`, `history`, `events` and `stats` drop columns that do not fit. `NO_COLOR` turns color and bold off. Scripts that parse text output need `-o json`.
- `history`, `events` and `compose events` print a header row, and so does `stats` on a terminal. `compose events` starts with the time.
- `stats --watch` redraws on the alternate screen without flicker, and restores the terminal on exit.
- Help fits in 100 columns and wraps in its columns on a narrower terminal. Its examples use session IDs in the current format, such as `20261207-150000`. Messages longer than the terminal is wide break between words.
- `archive save` and `archive ls` print the directory once and list file names, instead of repeating the full path; `-o json` keeps `path`.
- Progress lines of `run --replicas` and `compose` name the machine they are about.
- `nomad status` and `nomad stop` print `nomad stopped`, like `mux`. `rm --dry-run` labels its preview on stderr.
- Missing-argument errors use one wording, such as `exec needs a COMMAND`.
- `usage --all` and `usage --watch` print tables on a terminal, token counters and costs apart, with `+` on what was added since the previous reading. `history` shows a reading there as its token total or its cost and rate. Redirected, both still print `key=value` lines.
- `doctor` rows name the selected backend and the files they check, start in lower case except for names, and say `not found` instead of quoting Go's `executable file not found in $PATH`. The `name` and `message` values of `doctor -o json` change with them.
- `rename` and `job run|stop` separate their columns by two spaces. `drain` and `supervisor enable|disable` print lower case, like `mux` and `nomad`.
- `node stats` prints a summary on a terminal. Redirected, it still prints all metrics as JSON.
- An error that quotes remote output, such as a failed launch, keeps its line breaks on a terminal, indented. Redirected, it stays on one line. A failed replica's log goes under its row in the same way.
- The project page is four short views instead of twelve and mentions the RunPod backend.

### Fixed

- `export`, `artifacts pull` and `archive save` say `session ID has no artifacts` instead of showing the remote `tar` error, and `artifacts ls` prints `no artifacts`.
- `stats --all` names a session without readings once, not every second.
- Managed Nomad starts on a private address. Nomad reported its leader at `127.0.0.1`, which Sortie did not accept, so every `nomad start` and every managed `run nomad` ended in `Nomad leader timeout`.
- `job run` shows Nomad's reason for refusing a jobspec, with its line, instead of `HTTP 400`, and names a missing file. `job` and `node` commands say that a job or node does not exist instead of `HTTP 404`.
- A failed host key check is named once, not three times. `doctor` and `update` do not repeat `GitHub token`. A missing SSH key for a cloud VM and an unreachable machine are described without nested parentheses. Hints such as `(see sortie rename --help)` join the parentheses that end a message.
- `cp` names the path that is missing or already exists, and checks a remote destination before it sends the data. It used to show `Process exited with status 1` or the remote `tar` output. Other errors from a machine end in `(exit N)` instead of starting with that text.
- Long results of `batch`, `compose` and `run --replicas` wrap in their column on a terminal, and `batch stats` separates its readings with commas there. A wrapped `Usage:` line breaks between its alternatives, and a launch message keeps each command on one line.
- `usage` and `history` cut the billed time of RunPod pods: 1h10m showed as `1h1`, and 70 seconds as `1m1`.
- A missing `git` or `gh` is reported as such instead of `not in a git repo: git rev-parse: exec: ...`. `session import` names the file it cannot read, `pause` and `resume` name the backend that cannot do it, and unknown sessions and contexts point to `sortie ls` and `sortie context ls`.
- `node ls` fits in 80 columns: it leaves out what does not fit, and `DRAINING` when no node is draining.
- An empty `.git` directory in a parent directory, such as a sandbox leaves in `/tmp`, no longer counts as a repository. Commands without an ID answered `no session for /tmp` below it.
- `budget` rounds machine-hours to two decimals instead of printing values such as `2.58472e-05`.

## 0.46.0

### Added

- RunPod GPU cloud backend (`--backend=runpod`) using REST API v2 (`https://api.runpod.io/v2`) with `RUNPOD_API_KEY` (or `~/.runpod/config.toml`) Bearer auth, same-host HTTPS redirect guard (`httpguard`), error redaction (including `rpa_...` tokens), Secure Cloud default, `NVIDIA_DRIVER_CAPABILITIES=all`, server-side `stopAt` from `--ttl`, direct TCP SSH (`ports: ["22/tcp"]`, `env.PUBLIC_KEY` via `vm.UsablePubKey`), early pod-ID/rate persistence for Ctrl-C rollback, zero-TOFU SSH host-key pinning and `cuInit(0)` CUDA health checks via `POST /v2/pods/{id}/exec` over TLS, 8m startup / 30s proxy-only fail-fast replacement, and automatic candidate fallback on transient capacity errors (never retrying account limits).
- RunPod launch flags (`--gpu=SPEC|auto|best-value|cheapest|best-vram`, `--gpu-count`, `--runpod-cloud`, `--runpod-image`, repeatable `--runpod-opt`), env vars (`RUNPOD_API_KEY`, `SORTIE_RUNPOD_GPU`, `SORTIE_RUNPOD_GPU_COUNT`, `SORTIE_RUNPOD_CLOUD`, `SORTIE_RUNPOD_IMAGE`), `config.yaml` context fields (`gpu`, `gpu_count`, `runpod_cloud`, `runpod_image`), and Compose `sortie.yaml` service fields (`gpu`, `gpu_count`, `runpod_cloud`, `runpod_image`, `runpod_opt`).
- `sortie gpus` command and shared bang-for-the-buck GPU ranker (`tflops` default by dense FP16/BF16 `TFLOPS/$`, `blender` by Blender OpenData Cycles median score/`$`, `fp32`, `llm`, `training`, `balanced`, `vram`) backed by `/v2/catalog/gpus` with automatic unauthenticated `api.runpod.io/graphql` fallback.
- USD spend accounting (`estimated_usd`), live burn rate (`burn_rate_usd_per_hour`), per-backend breakdown (`by_backend`), and hard `--daily-usd` launch guardrail in `sortie budget`.
- A project page at <https://maci0.github.io/sortie/>, served from `site/`.

### Changed

- `sortie pause` and `sortie resume` support RunPod pods (`POST /v2/pods/{id}/action` `stop`/`start`), closing/reopening local budget intervals and refreshing dynamic SSH IP/port and pinned host keys on resume.
- `sortie usage` reports RunPod pod billing (`/v2/billing/pods` exact spend or live uptime estimate, hourly rate, GPU/disk breakdown, billed seconds, and account balance) and saves a final reading to `events/` before `sortie rm` deletes the pod.
- `sortie inspect` and `sortie ps -o json` include `gpu`, `gpu_count`, and `cost_per_hour`; `sortie doctor --backend=runpod` verifies `RUNPOD_API_KEY`, SSH key, account balance/billing mode (`/v2/billing/balance`), active GPU quota and hourly spend-rate limit (`/v2/account/limits`), and untracked `sortie-*` pods (`/v2/pods`).
- `blender` profile: auto-installs SHA256-verified Blender across official mirrors (`5.3.1` on NVIDIA driver `>= 580`, `5.2.6` on older drivers; `BLENDER_VERSION` override) when absent on Linux x86_64, verifies `cuInit(0)` to refuse silent CPU fallback, and auto-enables Cycles GPU rendering (`OPTIX`/`HIP`, `BLENDER_CYCLES_DEVICE` override).
- Added `docs/backend/runpod.md` and updated backend, profile, setup, budget, architecture, threat-model, README, and bundled agent skill docs for RunPod, cost accounting, and GPU discovery.

## 0.45.0

### Added

- `sortie skill install --force` (`-f`) to refresh an outdated or modified `SKILL.md` atomically while still refusing symlinks.

### Changed

- Expanded the bundled agent skill (`skills/sortie/SKILL.md`) with non-interactive execution rules, JSON/schema guidance, Grok `--keep`/`--no-hold`/`keepalive --no-turn` lifecycle details, fleet workflows, and diagnostics.
- Improved agent-facing CLI help and schema (`--help`, `run --help`, `inspect --help`, `logs --help`, `help backend NAME`, and `schema` `x-non-interactive`).
- Condensed post-0.38 lab reports, session/backend docs, and Go package comments, and updated `docs/sessions/libvirt.md` and `README.md` for turn-ended Grok VMs and expired-session pruning.

## 0.44.0

### Fixed

- Report unarchived Grok VMs whose agent chat turn ended (`BACKGROUND_COMPOSER_STATUS_FINISHED` / `IDLE`) as `running` instead of `finished` in `ls`, `ps`, `status`, and `inspect` (including `-o json` and `--all=false` / `--filter status=running`), as `running` (or `paused` when unreachable over SSH) instead of `shutoff` in `libvirt`, and as `idle` instead of `finished` for untracked agents in `doctor`, while keeping internal turn-resume triggers in `status` and `keepalive`.
- Map expired Grok composers (`_EXPIRED`) to `stopped` (and prunable) in `grokStatusOf`, `Prunable`, and `GrokFeed`, and reflect expired sessions in `prune` help and empty-list notes.
- Shorten Unix socket temporary paths in `listenPrivate` tests for macOS `sun_path` limits.

## 0.43.0

### Fixed

- **Security and path hardening**: validated remote OS/arch tokens in `locateAgentBinary`/`findAgentBinary`, blocked `..` and `~user` traversal before `path.Join` in `cp` uploads, re-verified every existing directory before `sync` publish, re-verified SHA-256 checksums via `OpenNoFollowRegular` during `update` binary replacement, guarded `listenPrivateAs` against symlinked socket directories, enforced `O_NOFOLLOW` and path-traversal/FIFO guards in `sortie-agent` (`sync_inspect`, `log_tail`, `events.ndjson`, `daemon.lock`, socket removal), fixed Zig tarball hardlink and dot-segment symlink gate bypasses plus `WORKDIR` edge checks in `setup.sh`, ran exact env-secret redaction before credential-regex masking in `launchError`, validated GitHub ref names/repos/subdomain labels, guarded `OpenNoFollowRegular` on Windows with `os.SameFile`, and sanitized untrusted remote/agent output in `agent`, `health`, `history`, and session loading (`NomadIP`, `CachePaths`, all `unicode.Cf` runes).
- **Concurrency, shutdown, and resource leaks**: isolated per-connection `writeMu`/`inflight` maps in `agent.Server`, fixed `Daemon.Run` and `ProxyStdio` shutdown deadlocks, fixed `port` half-closed relay cancellation deadlocks and `sharedVM` lease races, eliminated the `libvirtWatch` 100% CPU busy-spin on paused Grok sessions and its `isHeld`/reader TOCTOU race, prevented canceled `listenPrivate` contexts from unlinking live sockets, released stale SSH links before fallback in `libvirt` display/capture, stopped `writeGate` before returning on `OpenSession` cancellation, fixed `muxServer` stderr/CloseWrite race, header-timeout vs slow-dial bug, and auth-fingerprint verification, closed idle HTTP connections in `openNomadJobLog` and `TailnetRendezvous`, fixed Nomad lease unlock ordering, child teardown waits, `drain` lock-before-output, and `pid > 0` guards, pruned `composeWatch` sync state, and closed `probePool` connections returned after `closeAll`.
- **Grok, backend, and remote script reliability**: redacted 32-hex boot topic tags and `$HOME` paths in Grok/Agy errors, scanned Connect error details past the 512-byte body snippet, stopped leaking double-wrapped `retry.Permanent`, guarded `initial_action_not_started` follow-ups when boot is inactive, skipped redundant `--no-hold` fallback when boot already started SSH, preserved stale-`FINISHED` grace windows on retry follow-ups, fixed `grok.Release` 404 races, `grok_feed` cursor handling, and `TailcatRendezvous` conflict replies, fixed Windows lock identity (`GetFileInformationByHandle`) and dangling-symlink deadlocks in `trustLock`, blocked multi-hop HTTPS downgrades and secret-topic URL leaks in `ntfy`/`httpguard`, fixed `sudo` signal/wait handling and trap ordering in `k0s`/`ghrunner`/`buildkit`/`postgres`/`redis` profiles, `noclobber` stops in `workload`, `bench_cpu` barrier abort, `ci.yml` macOS shellcheck PATH, and `make vuln` omit tags.
- **CLI parsing, supervision, and display**: fixed `--` value detection in `parseMixed`, `batch`, and `compose`, moved `SORTIE_MUX` validation into `dispatch` and `vm.CacheRelays` before monitor/mux startup, prevented misplaced-output errors from echoing unknown commands or flag values, added SHA-256 v3 empty-bundle detection in `pull`, buffered `ls --format` writes, honored stdout write errors on `exitCode` returns, fixed `completion` `-` and short-flag handling, registered guest supervision on `compose`/fleet launches, verified `startMonitor` inodes across races, fell back to `now + ttl` in `schedule`, fixed `stats` UTF-8 truncation, and fixed `vnc`/`libvirt`/`echo` bounds, integer overflow, XML/SGR parsing, and clipboard/callback caps.

## 0.42.0

### Added

- `sortie upgrade` as an alias to `sortie update`.

## 0.41.0

### Changed

- `sortie help CMD ACTION` prints subcommand help matching `CMD ACTION --help` (including `compose init`, `watch`, `rolling-update`, and `template`).
- Multi-action commands, `help TYPE NAME`, `run` enum flags, `ls --sort`/`--filter`, and Compose service lookups suggest close matches (`did you mean ...?`) on typos without echoing user tokens, while requiring a single edit or adjacent swap for short (<=4-rune) targets.
- Shell completion scopes flags for `agent` and `mux` actions, omits experimental `agy` from `--backend` unless `SORTIE_EXPERIMENTAL_AGY=1` (keeping `help backend agy`), completes `ls --filter` keys/values, `batch --label` values, `--template` names, `help CMD` actions, and top-level `-h`/`--help`/`-v`/`--version` flags.
- `sortie context` exposes nullable `no_hold` in JSON (matching `schema`) and `No-hold:` in text `context show` for Grok contexts; `SORTIE_NO_HOLD` accepts `off` and is documented in `sortie --help` `ENVIRONMENT`.

### Fixed

- `sortie mux start --idle=0s` reports `--idle` instead of `--interval`, and `mux status`/`stop` reject `--foreground=false` and `--idle` consistently with other action-scoped commands.
- `sortie agent` rejects misplaced `--force` and `--limit` flags before validating flag values.
- Wrapped long help lines in `doctor`, `attach`, `ssh`, `exec`, `profiles`, `schema`, `compose rolling-update`, and the `session` line in `sortie --help`, and removed unused `not_found` errors from `completion` and `libvirt` in `schema`.

## 0.40.0

### Changed

- Marked the `agy` (Antigravity) backend experimental and gated new launches (`run`, `doctor`, Compose `up`/`scale`/`reconcile`/`rolling-update`) behind `SORTIE_EXPERIMENTAL_AGY=1` due to strict Antigravity agent-environment quotas and SSH setup refusals; existing saved `agy` sessions remain inspectable and removable without the flag, and `doctor --all` skips Antigravity checks unless opted in.

## 0.39.0

### Added

- `sortie libvirt` supports inspection, lifecycle, and metadata actions from `virt-manager`, `virsh`, and `virt-xml`: monitoring/guest reads (`dommemstat`, `domblkstat`, `domblkinfo`, `domifstat`, `vcpucount`, `domhostname`, `domfsinfo`, `guestinfo`, `domcontrol`, `domjobinfo`, `domtime`, `desc`, `net-dhcp-leases`, `domcapabilities`), start/run (`create`, `createWithFlags`), shut down (`shutdown`, `shutdownFlags`), force off (`destroy`, `destroyFlags`), reboot/reset (`reboot`, `reset`), pause/resume (`suspend`, `dompmsuspend`, `resume`), zero-token wake (`dompmwakeup`), delete (`undefine`, `undefineFlags`, and inactive virtual storage volume delete), rename & label edits (`domrename`, `desc`, `edit` / `defineXML`, `virt-xml`), and VNC PNG capture (`screenshot`).
- `sortie pause [ID...]` ends a Grok agent's active turn (`PauseBackgroundComposer`) without stopping the VM and marks the session `no_hold` so future commands keep it awake with zero-token `/proc/uptime` reads instead of reopening LLM turns.
- `sortie keepalive --no-turn --pause ID...` pauses active Grok agent turns and marks sessions `no_hold` before starting the 5-minute zero-token wake loop.
- `SORTIE_NO_HOLD`, `config.yaml` `no_hold`, and Compose `no_hold` default Grok launches to `--no-hold`; `sortie run --hold` overrides them per launch.

### Changed

- Grok launches and follow-up resumes pin `modelName` to `composer-2.5` (faster setup, fewer model steps/tokens, and avoids additional-usage pricing errors), set the composer name in `StartBackgroundComposerFromSnapshot` field 50, omit all mentions of `sortie` from agent prompts (using `~/.vm-{holding,release,connected}`, `/tmp/tc-*`, and `$HOME/.cache/tc`, while keeping legacy release/holding compatibility and `GrokSortieAgents` matching for older VMs), use a compressed sortie-free bash `boot`-rendezvous launch prompt (`bootHoldPrompt` ~79 input / ~273–294 total tokens, `bootNoHoldPrompt` ~33 input tokens) with automatic fallback to the combined 1-command SSH bootstrap+hold on unbuilt snapshots, and combine SSH bootstrap and hold into one command on non-`boot` launches without `--message`.
- `sortie usage` and `sortie rm` track token overhead (`source`, `model_steps`, `followups`, `launch_tokens`, `followup_tokens`): exact per-run counters when `CURSOR_API_KEY` is set (`source=api`), with automatic lower-bound fallback from `GetBackgroundComposerConversation` (`source=conversation`) when `CURSOR_API_KEY` is absent.
- `grok.Resume` sends a self-contained single-command hold loop (`holdCommand` + background wait instruction), detects explicit hold refusals without `DECLINED` (`refusedHold`), and retries idempotent `PauseBackgroundComposer` calls on transient errors.
- `grok.Provision` on `--no-hold` calls `PauseBackgroundComposer` immediately in parallel once SSH is up instead of waiting for startup warnings and rename.
- `sortie keepalive` applies exponential backoff on rapid consecutive turn-ends, warns on startup when using `--no-turn` (or `no_hold` sessions) that VMs stay awake only while the `sortie` process stays running on an online host, and automatically falls back to zero-token `/proc/uptime` reads (5m interval) if a Grok agent declines to hold or ends its turn repeatedly without holding.
- `sortie compose watch` dials through `dialVM` so suspended Grok VMs auto-wake without starting an agent turn.
- Shell completion lists sessions for `sortie pause`.

### Fixed

- `resumeAgent` no longer sends follow-up prompts on `--no-hold` sessions from `status` or `wait`; `status` wakes unreachable `--no-hold` VMs via `/proc/uptime`, `wait` and foreground `run --no-hold` keep `--no-hold` VMs awake periodically while waiting, and the detached local supervisor (`runMonitor`) keeps supervised `--no-hold` VMs awake.
- `waitSession` throttles periodic `resumeAgent` checks to `resumeEvery` (2m) instead of calling Grok's status/resume path on every 2s/10s poll.
- `noHoldPrompt` instructs the agent to end its turn after both steps succeed when `--message` is set, and `--no-hold` launches fail fast on explicit `FAILED` replies or empty turns that never ran setup instead of hanging until `AddressTimeout`.

## 0.38.0

### Changed

- Minor release rolling up the 0.37.1 to 0.37.4 performance, binary size, power, and reliability improvements (no additional code changes since 0.37.4).

## 0.37.4

### Changed

- `sortie-agent` drops `net/http` (removing `net/http`, `crypto/tls`, `crypto/x509`, and `golang.org/x/net` from `cmd/sortie-agent`) in favor of a raw loopback HTTP/1.1 `net.Dialer` probe (`loopbackHTTPGetOK` / `parseHTTPStatus2xx`, strict `127.0.0.1`/`[::1]`, 2 s deadline, zero redirects), shrinking `.scratch/sortie-agent` from `7,975,212` to `4,165,932` B (`-47.8%` vs `0.37.0`; `-46.0%` vs `7,721,260` B post-Wave 5). Unifies `metricRing` and `eventRing` behind generic `ring[T any]` (`-12` net LoC) and switches `/proc` reads to pooled `syscall.Open`/`Read` scratch buffers with inline ASCII byte parsers (`-99.5%` to `-99.8%` B/op on `/proc` readers, `-99.7%` B/op on `handleMachine`, `-44.4%` 10 s idle daemon syscalls from `142` to `79`) (`internal/agent`).
- `Makefile` adds `EXTRA_OMIT_TAGS := ts_omit_dbus,ts_omit_ssh` while keeping the pinned `TAILCAT_TAGS` verbatim, shrinking `.scratch/sortie` from `32,383,276` to `31,490,348` B (`-892,928` B, `-2.76%`).
- `internal/vnc/` inlines bit-exact BT.601 fixed-point 4:2:0 conversion in `paintJPEG`, splits/BCE-hints `predict`, and adds a native 32-bit LE BGRX scanline memcpy fast path in `appendPixels` (`209,981` → `6,143` ns/op, `34.2×` faster, `42.7 GB/s`, `0` B/op, `0` allocs/op).
- `internal/vm/mux_unix.go` replaces `muxServer.reap()`'s ticker with a 0 Hz event-driven timer disarmed when idle (`0` wakeups across 10 m idle under `testing/synctest`).
- `internal/textbound/` adds pure-ASCII fast paths across `HasControl` (`9.8×`), `stripControlsString` (`Snippet` `12.7×`, `SingleLine` `10.8×`), `TrimEnvToken` (`7.6×`), `truncateBytes` (`1.26×`), `HasVariationSelector` (`2.2×`), `DisplayPath` (`1.4×`–`2.1×`), and `RedactHome` (`1.16×`–`1.18×`).
- `internal/libvirt/` replaces reflection XML marshaling with byte-exact `strings.Builder` writers and an inline XML 1.0 UTF-8 escaper (`-93%` to `-94%` B/op, dropping `encoding/xml` completely from the `sortie` binary), removes padding allocation in `xdr.go`, writes `allStats` directly into `e.b` (`AllStats1000`: `7,030` → `1` alloc, `-87.2%` B), and adds `encodeListAll`/`encodeListLimit`. `internal/session/` validates `ValidID` with inline ASCII calendar math (`5.8×`), pools bounded `Load` buffers (`-26.2%` B), checks trailing JSON bytes directly, and deduplicates `os.Stat`/NFC work in `Resolve` (`-24.3%` to `-24.6%` B, `-300` to `-3,000` allocs).
- `internal/cli/`, `internal/backend/`, and `internal/github/` unify `protoUintField`/`protoBytesField` into `protoField`, extract `cloneClient`, reuse hardened `github.FileSHA256` (`OpenNoFollowRegular`) and `findAgentBinary`, add `flagWasSet`/`parseNoArgs`/`parseExact`, typed `parseRunOptions` closures, `runBoundedCtx` (migrating `listOnce`, `probeStore`, `pollKeepalive`, and `grok_agents`), `newTempArchive` (close-before-remove on Windows), `stageRollback`, `watchReadableSessions`, `readRegularJSON[T]`, `errors.AsType` cleanups (`-137` net LoC), and stdlib-exact `writeXMLText` (dropping `encoding/xml` from `internal/cli`).

## 0.37.3

### Changed

- `internal/vnc/screen.go` replaces `io.CopyN` in `zstream.more` with `AvailableBuffer()` + `io.ReadFull` (eliminating `io.LimitReader` heap allocations), batches Tight row reads, pre-packs native-endian BGRA palette entries, and adds a `YCbCrSubsampleRatio420` scanline fast path in `paintJPEG` (`BenchmarkPaint/text` `-13.9%` latency, `-96.1%` B/op, `-16` allocs/op vs 0.37.0; `photo` `-9.9%` latency, `-31.9%` B/op, `-3` allocs/op vs 0.37.0).
- `internal/cli` extracts `openNomadClient`, `readRegularFileCapped`, `openAgentIfEnabled`, `eventsDirWatcher`, `lockAndReadFleetState`, and `runBounded`, and consolidates `probeStatusOn` (`-33` net production LoC across 21 files).

## 0.37.2

### Changed

- `internal/vnc/screen.go` reuses `zlib.Reader` instances via `zlib.Resetter`, pre-grows `z.packed` up to `1 MiB`, reuses Tight row/above/palette/JPEG buffers, and reads small headers into stack buffers (`BenchmarkPaint/text` `-96.1%` B/op, `-15` allocs/op, `-15.4%` latency; `photo` `-31.9%` B/op vs 0.37.0).
- `internal/cli` migrates 7 remaining atomic temp-file writes to `textbound.WriteFileAtomic` (`cmds.go`, `supervision.go`, `supervision_startup.go`, `fleet_state.go`, `fleet.go`, `config.go`, `nomad_security.go`), extracts `walkGitObjects`, `runEvery`, `(*sharedVM).reuse`, `flockNonBlocking`, and a shared `probe_pool` `finish` closure, removes dead test-only wrappers (`probeHealth`, `reconcileStates`, `reconcilePass`, `registerNomadJob`, and production `manifest`), applies `cmp.Or`/`errors.AsType` cleanups, gates `events/` `--follow` scans on directory `ModTime` with a 30 s fallback, backs off `libvirt` display prep when `port == 0` with `spare.nudge()` wakeup, adds bounded backoff on budget/install/mux/pull locks and eases `monitorPause`, and uses incremental byte offsets in `screenshot.go` (`-84` net production LoC).
- `internal/session/session.go` adds bounded exponential backoff (`10 ms -> 200 ms`, clamped to remaining deadline) in `Store.lock()`, and `internal/gitrepo/gitrepo.go` uses `slices.Concat` in `configRead`.

## 0.37.1

### Changed

- `sortie libvirt` pauses event delivery with zero idle timers when no reminders are pending (previously polling every 250 ms), disarms reminder timers immediately when descriptions are read or clients disconnect, deduplicates queued events in O(1) with a head-index queue, backs off directory polling from 100 ms to 5 s while idle, caches boot-invariant hardware facts and session UUIDs, prunes unused host lock entries, and eliminates per-call XML/map allocations (`internal/libvirt`, `internal/cli/libvirt.go`).
- `sortie libvirt` display relay pauses its 10 Hz fence keep-warm ticker when idle, stops pending update timers on attach or close, shrinks drained zlib buffers above 1 MiB, batches screen locking per rectangle/tile, parses JPEG dimensions in one pass, buffers ZRLE reads, and hoists pixel-format decoding outside the pixel loop (`internal/vnc`).
- SSH dialing loads signers, host-key callbacks, and `known_hosts` once per mux attempt and caches `certAuthority` lines (`internal/vm`); keepalives skip probes while data is arriving and reuse a single timer; `Stream.Call` checks the framing prefix before converting lines to strings; terminal echo matching and stall tracking avoid per-byte and per-chunk allocations/timer resets (`internal/echo`, `internal/stall`).
- `sortie-agent` removes per-call regex compilation, reuses a loopback HTTP client, caches `uname -m` and `CLK_TCK`, caches `nvidia-smi` availability and results, checks `.control.lock` via in-process `flock` instead of spawning `flock`, reuses one SHA-256 hasher across `sync_inspect`, stretches idle daemon sampling to 30 s, sleeps directly until `ReleaseAt` on timed-out workloads, bounds ring-query pre-allocation, and queues cancellations asynchronously (`internal/agent`).
- CLI transfers buffer tar temp-file writes (`128 KiB`), skip per-file `fsync` on throwaway cache staging dirs, remove duplicate `sync` tree walks, clean upload staging dirs in the publish command, check remote cache directories before opening local snapshots, skip `fsync` on unchanged pre-existing git objects during `pull`, cache unchanged `compose watch` trees for 30 s, back off Nomad stop polling to 1 s and lock loops with bounded backoff, and inline `sleepOr` timers (`internal/cli`, `internal/backend/trustlock.go`).
- Shared internal helpers remove duplication across the CLI probe pools and `run_state` cursors (`internal/cli/probe_pool.go`, `reconcile.go`, `stats.go`, `cmds.go`, `supervision_unix.go`), atomic temp-file writes (`internal/textbound.WriteFileAtomic` adopted by `internal/backend/agy.go`, `internal/session/session.go`, `internal/vm/relays.go`), SSH stdio setup/teardown and mux eviction (`internal/vm`), Grok HTTP retries and cloud prompt framing (`internal/backend`), and `slices.Clone`/`slices.Concat`/`bytes.Clone`/`max` cleanups (`internal/gitrepo`, `internal/remote`, `internal/textbound`).
- `session.Store.Resolve` stats `repoDir` and each session directory once instead of up to three times; `Load` and `List` pre-allocate buffers and slices; `ValidHostKey` uses `strings.Cut` without slice allocation; `textbound` caches normalized `$HOME` (`internal/session`, `internal/textbound`).
- `Makefile` clears `GOMODCACHE`, `GOROOT`, `GOTOOLCHAIN`, `GOWORK`, and `GOENV` in parse-time `HOST_OS`, `HOST_ARCH`, and `LOCAL_GO` probes to match the `GOMODCACHE` probe.

### Fixed

- `internal/libvirt` clamped storage pool available bytes when `DiskUsedKiB` exceeds `DiskKiB`, preventing `uint64` underflow (~18 EB) in `procStoragePoolGetInfo` and pool XML.
- `internal/vm/mux_unix.go` stopped wrapping non-host-key `resp.Permanent` errors as `errHostKey`.
- `internal/vm/vm.go` switched `UploadCtx` failure/cancel cleanup from `v.RunCtx` to `v.CleanupCtx` so closed connections redial to remove temporary uploads.
- `internal/agent/supervise.go` waits for superseded supervision goroutines to exit and moves plan-file disk I/O onto `planMu`, preventing replacement races and mutex stalls during `fsync`.
- `internal/agent/handlers_linux.go` reads `/proc/net/tcp6` alongside `/proc/net/tcp`, fixing the IPv6 loopback (`[::1]` and `::ffff:127.0.0.1`) blind spot for health and VNC listener detection.
- `internal/cli/environment.go` closed superseded `*vm.VM` connections explicitly inside `(*serviceCheck).wait` instead of deferring inside the retry loop.
- `internal/cli/history.go` routed `lastUsage`/`lastExit` through `findEvent` using `textbound.OpenNoFollowRegular` with a capped stack buffer (matching `history()`).

## 0.37.0

### Added

- `sortie usage [--watch] [ID | --all]` reads Grok token and cache counters from the Cloud Agents API via a user key in `CURSOR_API_KEY`. `--watch` prints deltas. Readings are saved as lifecycle events; `rm` saves a final reading before deleting the conversation.
- `sortie recover ID` connects to the VM of a cloud launch interrupted before its address arrived, leaving a ready shell session without starting another profile. JSON output adds `connected`.
- `sortie mux start|status|stop` runs an optional local SSH connection multiplexer daemon on Linux and macOS (`SORTIE_MUX` sets an absolute socket path or `off`/`0` to bypass).
- `sortie keepalive --no-turn` pokes Grok VMs via a `/proc/uptime` read without starting an agent turn (default interval 5m).
- Opt-in `sortie-agent` (`cmd/sortie-agent`, `internal/agent`, `make build-agent`) serves `stats` (optional `nvidia-smi` GPU counters), `inventory`, `machine`, `run_state`, `health`, `sync_inspect`, and `log_tail` over SSH stdio when `SORTIE_AGENT` is set. Covers `stats`, `inspect`, `health`, `sync`, `wait`, `reconcile --watch`, `ls --watch`, and `supervisor`. Disabled by default.
- Opt-in resident `sortie-agent` daemon (`SORTIE_AGENT` + `SORTIE_AGENT_DAEMON=1`) and `sortie agent status|events|metrics|stop [ID]`: enforces `--timeout`, `--ttl`, and `--restart=on-failure` on the guest while disconnected, buffers metric and event rings, and refuses shutdown while supervision plans remain active unless `--force` is passed. Disabled by default.
- `sortie run --backend=grok --no-hold` (opt-in): ends the Grok agent turn once SSH is up (and calls `PauseBackgroundComposer` on `--rendezvous=boot` launches without `--message`); `status`, `wait`, and `keepalive` skip follow-ups and rely on `/proc/uptime` reads instead.
- `sortie doctor` validates `SORTIE_MUX` and `SORTIE_AGENT` when set and reports their optional status under `--all`.
- virt-manager shows more about the machines of `sortie libvirt`: operating system, CPU model, disk, network interface with addresses, disk activity, and in the description the kernel, checkout, image and labels. The Virtual Networks and Storage tabs list a network and a pool per session.

### Changed

- A Grok VM holds its turn with one command polling for release every 30s instead of a ~58-minute sleep re-run each time Grok backgrounded it. Release is noticed within 30s; Grok still wakes the agent about every 55 minutes, for ~2 model steps instead of 3.
- The launch prompt states that you want SSH access from your machine, that the wait keeps the VM up, and where a Grok agent can verify the requester. In test launches 138 of 139 agents accepted it, versus 37 of 45 with the 0.36.0 prompt ([launch prompts](docs/labs/grok-hold-prompt.md)). Antigravity receives only the first part.
- A Grok launch whose agent refuses SSH setup or the wait releases it and retries with a new agent and the same prompt, up to 3 agents total (previously the first refusal failed the launch; `--message` still stops on first refusal). Refusals without `DECLINED` (such as "I will not run that bootstrap") and replies from agents that never ran setup are recognized. A launch that runs a profile or a `--setup` script waits for the agent to hold the VM first, about 25 seconds more with `boot`. A plain `shell` does not wait.
- Grok launches also read the VM's address via Grok's API, preventing delays or failures from lost reports. When no address arrives, the error states whether the VM and its SSH server started and quotes Grok's failure reason. It also quotes Grok's boot events: the VM's status while Grok still creates it or once it failed, and a non-zero exit code of the environment's `install` or `start` command. The output of these commands is not shown, since it can hold secrets.
- `--rendezvous=boot` is the default on Grok: the repository's Grok environment starts SSH at VM boot without waiting for the agent (40 VMs ready in 14–21s vs 36–109s for 5 via the agent). The first launch per repository and SSH key adds a terminal, plus a `start` command if absent, to your personal Grok environment (if you had terminals without `start`, they now run too). That first launch, and any whose boot step fails, falls back to agent SSH setup. SSH can now open before the agent answers; the agent of a plain `shell` declining afterward is not replaced, and `status`, `wait`, `keepalive` and attached sessions warn that Grok may recycle the VM. `--rendezvous=tailcat` preserves the old behavior; `sortie system prune-boot --yes` removes the terminals. Antigravity keeps `tailcat`.
- `--rendezvous=boot` announces launches via a file written through Grok's API instead of a tailcat gate on every repository VM (~4s faster). The first launch after updating adds a new terminal and uses its agent; 0.36.0 terminals stay for 90 days or until `prune-boot`.
- `sortie keepalive` reopens a Grok turn within ~10s after it ends, at most once per minute per agent, while still checking every session each `--interval`. `sortie ls --watch` also refreshes on Grok agent changes.
- `stats`, `stats --all`, `stats --watch`, `libvirt`, `wait`, `supervisor` and `compose watch` reuse persistent SSH connections; polling commands keep one streaming SSH channel open instead of execing per tick, and `sync` batches inspection, directory creation and changed-file upload into one archive transfer (1 command unchanged, up to 3 uploading).
- `inspect` shares one SSH connection for run state and resource inventory; `reconcile --watch` and `ls --watch` reuse pooled SSH connections and streaming channels; `supervisor` shares one SSH connection with `--publish` port forwards.
- Grok launches check `initial_action_not_started` (warning and sending the prompt once on non-boot launches).
- Explicit SSH dials (`attach`, `ssh`, `exec`, `cp`, `sync`, `archive`, `port`, workload control, single-session `stats`, and artifact downloads) auto-wake suspended Grok VMs once via `grok.Wake` on transient dial failures without starting an agent turn.
- Updating a Grok environment's `install` command triggers `TriggerEnvironmentBuild` best-effort so later VMs boot from a warm cache.
- Commands that connect to a cloud VM over tailcat keep the list of relays for a day instead of downloading it each time, which took about 1 second.
- virt-manager no longer freezes while `sortie libvirt` connects to a display. If that fails, `sortie libvirt` prints the reason.
- The text console of `sortie libvirt` shows its prompt at once, since a shell waits on every connected machine. With a round trip of 238 ms it took 2.5 s.
- Characters typed at a prompt in that console show at once instead of after a round trip.
- `sortie libvirt` fetches the picture of a TigerVNC display, such as that of a Grok VM, before its window opens, and keeps it up to date while the window is closed.
- `sortie libvirt` decodes the display of a machine itself and gives virt-manager plain pixels, so that large changes no longer keep virt-manager busy. The first redraw of a window usually shows the whole picture.
- While a display of `sortie libvirt` is in use, the connection to a distant machine no longer slows down when it rests. A change of the whole desktop of a Grok VM arrives after 0.6 s instead of 1.5 s, and is sharp within 6 s instead of more than 20.
- virt-manager no longer misses details that arrive while it loads its list. It ignores such events, so `sortie libvirt` repeats them.
- The graphs of `sortie libvirt` are read every second instead of every 5 seconds. New and removed sessions show within about 0.1 seconds instead of 5.
- `sortie libvirt` connects when it starts instead of when the first client does. It tries a machine that did not answer again after 1 second, then at growing intervals up to 30 seconds.
- `sortie libvirt` connects to 128 machines at a time instead of 8, at most 8 at one address, and lost machines no longer delay the others.
- `sortie libvirt` saves the last readings, so virt-manager shows the details of every machine at the next start before Sortie has connected. A machine that stops answering keeps them.
- `sortie libvirt` reads the states of all Grok agents in one call at the start instead of one per machine that does not answer. It dials a machine whose provider reports its end only every 10 minutes instead of every 30 seconds.
- The connections of `sortie libvirt` stay open for 5 minutes after the last client left, so that a reopened virt-manager is ready at once.

### Fixed

- A Grok launch no longer fails at once when Grok answers that agents start too fast (`429`). It repeats the request up to four times.
- `sortie doctor --backend=grok` and `sortie recover --scan` work on accounts with >1,000 Grok agents.
- A launch shows Grok's startup warnings, such as `No usable build for your environment, so this agent started on the default image without its setup.` They were not shown.
- A request that Grok refuses shows Grok's explanation, such as a branch missing on GitHub, instead of cut-off JSON.
- `sortie libvirt` took every distant VNC server for a near one and asked it for JPEG in high quality first, which was 4 times the data for a change of the desktop.

## 0.36.0

### Breaking

- Compose manifests need a `profile_name` for each service whose `profile` is a script path. `sortie ls` shows it instead of `custom`. `up`, `config` and other commands that launch refuse a manifest without it, while `ps`, `logs`, `wait` and `down` still accept one.

### Changed

- The VNC display of `sortie libvirt` opens faster and keeps up with changes on distant machines. Photos and video arrive as JPEG and become exact once they rest, updates no longer wait for a request each, and the display uses the SSH connection that is already open.
- `sortie compose init` writes a `profile_name` for a script.

## 0.35.0

### Changed

- `sortie screenshot` transfers the frame compressed if the VNC server supports ZRLE, as TigerVNC and QEMU do. The desktop of a Grok VM takes half the data.

## 0.34.0

### Added

- `sortie libvirt` shows the saved sessions in virt-manager and virsh, with state, CPU, memory and network graphs, a shell as text console and the VNC server of a machine as display, such as the desktop of a Grok VM. It runs no libvirt on the machines and cannot change sessions.
- `sortie screenshot [ID] FILE` saves the current frame of a machine's VNC server, such as the desktop of a Grok VM, as a PNG file.

### Fixed

- Two `pull`s of one session on the same computer run one after the other. One could remove the uncommitted work, stashes or detached commits the other had just saved.
- `start` and `restart` refuse while the session is being removed. On your own server the workload could start again after `rm` had stopped it, and kept running without a session.
- `sync` and Compose watch from Windows keep the executable permission of remote files and skip unchanged ones. They uploaded every executable file again and took its permission away.
- Launches wait when GitHub limits how fast deploy keys are created. They failed at once and were rolled back.
- The `docker`, `nomad` and `ghrunner` profiles and Grok Builds wait up to 5 minutes for another `apt`, such as the automatic upgrade of a new machine. They failed at once.

## 0.33.1

### Fixed

- Security: local `git` calls and `scripts/sortie-git-safe.sh` no longer run commands that a crafted repository's config names through Git LFS extensions and transfers, a remote helper given as a path, or `help.autoCorrect`, which reached the refused `ext::` transport. They no longer save a server's cookies to a file the config names, such as a shell startup file. Sortie's own calls also ignore the repository's aliases, which git could run as a remote helper.
- Security: local `git` calls no longer send a `~/.netrc` login to a proxy a crafted repository names or through a bundle URI, or run its upload-pack command on git before 2.39.4.
- Security: local `git` calls ignore the Git LFS storage directory a repository names. Git LFS deleted old files in its `tmp`.
- Security: local `git` calls no longer run a Git LFS extension hidden in another config key, which Git LFS before 3.8.1 reads.
- Security: on Windows, local `git` calls and `scripts/sortie-git-safe.sh` no longer run a repository's Git LFS extension when its config sets `core.unsetenvvars`, which hid sortie's settings from Git LFS.
- Security: a repository that names a command in a config section with `=` is refused on git before 2.31, which ignores the variables that turn it off.
- Security: keep the password of a proxy set in `HTTPS_PROXY` out of the output of cloud launches and connections.
- Security: `scripts/sortie-git-safe.sh` also pins diff and merge tools given as a path, merge tool layouts, rebase instruction formats, `git instaweb` and `git svn` settings. It refuses a repository that sets `sendemail.smtpServerOption` or `include.path`.
- Security: `scripts/sortie-git-safe.sh` refuses a repository that names a proxy or `http.curloptResolve`, which received your login. Set your own proxy in `~/.gitconfig`.
- Security: `scripts/sortie-git-safe.sh` refuses a repository whose `core.worktree` is outside it, where git replaced files, and ignores a `format.suffix` that is a path.
- Security: `scripts/sortie-git-safe.sh` no longer runs a command from a repository's Git LFS transfer arguments, ignores `lfs.storage`, where Git LFS deleted old files, and turns off Git LFS settings hidden in other keys, which Git LFS before 3.8.1 reads.
- Security: with git before 2.31, `scripts/sortie-git-safe.sh` refuses every repository whose config it has to override.
- Security: `scripts/sortie-git-safe.sh` refuses a repository that names a mail server or how git reaches it, which received your login from `git send-email` and `git imap-send`. Set your own in `~/.gitconfig`.
- Security: `scripts/sortie-git-safe.sh` keeps `credential.sanitizePrompt` on when a repository turns it off.
- Security: the `ghrunner` profile keeps the runner token off the command line, which every user of the machine could read.
- `stop` and `restart` keep the VM of a cloud session started without `--keep`. A profile that ended quickly could request the VM's release first, and its files were lost.
- `health` reports a running profile as ready or starting. It reported every one as stopped.
- A connection lost while a launch waits for a service healthcheck is dialed again. The launch timed out and was rolled back.
- `cp --resume` continues an upload after a dropped network. It was refused for up to two hours because another copy was running.
- `rm --all`, `prune`, `batch rm` and `compose down` ask GitHub for a repository's deploy keys once, also when the request fails. During a rate limit or an outage each session waited up to 4 minutes for the same answer.
- `update`, `rm` and launches give up on an unreachable GitHub after about 3 minutes per request. They could hang for 11 to 25 minutes.
- Grok Builds no longer fail for a repository that pins Rust at its root and keeps its crates in subdirectories.
- `sync` and `cache-save` say which path they refuse and why, such as a symlinked `/tmp` on macOS.
- `rm` releases an external provider's machine even when its session directory cannot be wiped. The machine kept running, also with `--force`.
- `rm` names the directory it cannot delete on a server and shows the remote error.
- A connection lost while a launch waits for its Nomad worker to register is dialed again. The launch failed and was rolled back.
- Grok Builds no longer skip the remaining toolchains when a repository's npm or Bun install script reads its input.
- Cloud VMs accept `.nvmrc` and `.node-version` files that name a release line or range, such as `22`, `22.x`, `>=20 <23`, `latest`, `lts/*` or `lts-jod`, or that hold comments or settings. They failed the Grok Build.
- Cloud VMs accept `.bun-version` pins with a leading `v`, a release line or range such as `1.2` or `^1.2.3`, `latest` or `canary`. They failed the Grok Build.
- Cloud VMs install the newest Go when `go.mod` names only a language version, such as `go 1.22`, or a version before 1.21. The install and the Grok Build failed.
- Cloud VMs install a uv release that meets the repository's `required-version`. The newest uv refused every command there and the Grok Build failed.
- Cloud VMs install Go for a repository that has `go.work` but no `go.mod` at its root.
- The `docker` profile leaves a running Docker alone. On Debian it could upgrade it from apt.
- Gauntlet launches treat `minimum_zig_version` as a minimum. A project that names a Zig development build failed setup.
- A directory upload or build cache restore cancelled while the machine unpacks it no longer leaves a partial tree at the destination, or part of a large one beside it.
- Ctrl-C stops `cp`, `sync`, `archive save`, cache transfers and repeated `--download` collections in the middle of a large local file.
- `cp --resume` keeps a complete download when Ctrl-C comes while it is verified.
- `job logs -f` returns an error when Nomad ends the stream. It exited 0 with part of the log.
- `port` and `--publish` carry up to 512 connections at once, not 32, and warn when they refuse one.
- An upload cut off by cancellation or a lost connection leaves no partial file on the machine. `sync` left one until the machine closed the connection, and a machine whose login shell is zsh, dash or ash kept it.
- Without `flock` on the machine, a connection lost during `stop` or `restart` no longer blocks later ones when the login shell is zsh or dash.
- On Windows, Ctrl-Z in `attach`, `ssh` and `exec -t` reaches the machine. It ended the keyboard input until the terminal was closed.
- `attach`, `ssh` and `exec -t` show colors and full-screen programs in the classic Windows console. It printed the escape sequences as text.
- `top` works on macOS and BusyBox machines. BusyBox shows memory size, and CPU time where it can, instead of percentages.
- One session record that cannot be read, such as one a newer Sortie version wrote, no longer stops `info`, `stats --all`, session name completion, `run --dry-run` or `run --replicas`.
- `prune` handles the other sessions beside a record it cannot read, names that record and exits 1. Its preview lists eligible sessions even when another session's agent cannot be read.
- `run --dry-run`, `run --replicas` and Compose accept an upload inside a directory that an earlier upload of the same worker creates.
- A `--ttl` or `--timeout` that passes while the computer sleeps applies when it wakes, in detached and foreground runs, `batch wait`, `compose wait` and `wait --timeout`. Before, it ran longer by the time asleep.
- `rm` refuses when a submodule or nested repository on the machine has work that is not on its remote. It checked only the checkout around it and deleted the work.
- `rm` refuses when the content of a Git LFS file is only on the machine. `pull` fetches just the pointer, and `rm` then deleted the file.
- `prune --yes` forgets a session whose `rm` was refused, as its preview says. A session with a pending release no longer appears in the preview.
- Launches, `rm` and other commands go on after the computer changes networks, such as to another Wi-Fi or a VPN. Requests to GitHub, Grok and ntfy waited on the lost connection. `--rendezvous=ntfy` and `gitref` launches timed out, and a failed Grok launch left its VM running.
- The help, schema and README name the options besides `--keep` that keep a cloud VM after its workload exits, and say that `--ttl` also removes the session when the workload completes.
- Closing the terminal during a launch rolls it back, as Ctrl-C does. The machine and its deploy key stayed.
- Launches work on SSH servers that set a low `MaxSessions`. The parallel uploads were refused with "open failed" and the launch was rolled back.
- `pull` into a partial clone of a private repository uses your own credential helper and SSH command. It failed, or waited for a user name.
- Launches work in a repository set up with `git lfs install --local`. They failed after a checkout.
- The check for uncommitted changes reads your own git attributes file. It refused clean trees.
- `scripts/sortie-git-safe.sh` works after `git lfs install --local` and reads your own git attributes file.
- A launch, its rollback, `rm` and Compose finish when the reader of their output is gone, such as `tee` after Ctrl-C or `head -1`. A machine kept running, or the Compose project stayed locked.
- Ctrl-C at a `compose init` prompt ends the command. It waited until the last question was answered.
- `rm` refuses, and `pull` saves, work that only a tag or another ref outside branches names, such as a landing Gauntlet parked for `--jobs-target`. `rm` deleted it.
- `rm` and `recover` save the last 256 MiB of a longer run log and say so. They refused it, and `rm` without `--force` never finished.
- `pull` no longer creates the machine's tags in your repository, where a tag named like a branch won over it.
- A failed session whose `--timeout` passes while the computer sleeps is kept until its `--ttl`.
- The supervisor startup entry records `PATH`, so that a monitor restored after a reboot finds `gh` and provider executables. Run `sortie supervisor enable` again.

## 0.33.0

### Breaking

- Cloud VMs report their address straight to the launcher over tailcat instead of ntfy.sh, which limits each IP address and bans busy ones. `--rendezvous=ntfy` selects the old channel. Older Sortie versions refuse the new session records.
- `--rendezvous=ntfy` with the `ssh` or `provider` backend is a usage error, like the other channels.
- `gauntlet` starts from the pushed commit when the VM's checkout is older. A diverged checkout, or local edits that conflict, fails the launch.
- `logs`, `top`, `artifacts ls` and `diff` no longer read standard input.
- `replicas: 0` in a Compose service starts no machine; it started one. It is refused with a pool `min` above 0.
- An empty command name, as in `sortie "$UNSET"`, is a usage error (exit 2). It printed help and exited 0.
- Setup scripts and healthchecks run with an empty standard input.
- Antigravity launches always use the default tmux server and record its directory, so `ls`, `rm` and `prune` find it from a cron job with another `TMUX_TMPDIR`. After the update, a session started on another tmux server reads as stopped. A settings link to a read-only file fails the launch.

### Added

- `--rendezvous=tailcat`, the new default for Grok and Antigravity. It needs no account or setup, and parallel launches share no request allowance. A launch stops before it starts a VM when no Tailscale relay answers.
- `profile_name` in a Compose service names a script profile. `ls`, `inspect`, `history` and other output show it instead of `custom`, and `ls -f profile=NAME` selects by it. Older Sortie versions refuse the record of a session that has one.
- `sortie journal --no-resource ID` records that you checked the backend and an interrupted launch left no machine there, so `rm` can remove the session. Nothing could remove it before.

### Fixed

- `--rendezvous=boot` no longer uses ntfy.sh. The first `boot` launch after the update installs a new terminal and goes through the agent.
- With `--rendezvous=ntfy`, Sortie waits a minute after a rate limit reply. Quick retries led to bans. A long `Retry-After` no longer hides the VM's address or an ended agent until the launch times out.
- Security: local `git` calls and `scripts/sortie-git-safe.sh` no longer run commands named by a crafted repository's config: hooks, oddly named filters, `ext::` transports, askpass, or an upload-pack command in a partial clone. The wrapper also pins aliases, proxies, editors, diff and merge tools, signing keys, trailers, archive formats, submodule updates, help viewers, browsers, web servers and mail commands. It refuses a repository that sets `remote.<name>.uploadpack` or `receivepack`, `gc.recentObjectsHook` or `includeIf`.
- Security: an exported `GIT_CONFIG` no longer lets a checkout's own filter commands run, in Sortie or in `sortie-git-safe.sh`.
- Security: with `GH_HOST` set or only an Enterprise login, `gh`'s token for that server is no longer sent to api.github.com.
- Security: a tailnet rendezvous accepts an address only from a Tailscale host.
- Security: a tailcat or Tailscale download is cached in a Grok snapshot only after its checksum matches. A broken one stopped SSH on every VM of that snapshot. Each repository with Sortie's install command gets one new Build.
- Removing a session of a renamed repository deletes its deploy key. It was reported deleted but stayed active.
- A rename during a launch no longer loses the machine address, agent or deploy key ID, and a rename during `rm` no longer brings the session back.
- `ls` no longer brings back a session that `rm` is removing.
- Failed launches and removals release Antigravity VMs, which held their quota slots. A launch that never requested a machine leaves no session or budget slot behind, and the `sortie rm` suggested after an incomplete rollback finishes the cleanup.
- `rm` finishes when GitHub does not let the token list a repository's deploy keys and no key was recorded, or the repository is gone. It names the key that may remain.
- Retrying a failed `rm --force` keeps the list of commits the first attempt dropped.
- Grok: a launch that ends before its create request is sent no longer leaves a session that `rm` refuses. An agent found after a lost create reply is recorded even in an unrecognized state. `resume` and `keepalive` report a lock file that cannot be created, `recover --scan` and `doctor` skip an agent deleted during the scan, and parallel launches no longer wait for the environment lock when nothing changes.
- A VM whose address arrives just as its agent ends its turn is kept. A GitHub rate limit while waiting for a `gitref` address no longer ends the launch.
- An external provider's machine is released when its output breaks the protocol before or after it names the handle. A provider `release` stops after 10 minutes and keeps the session for another `rm`.
- Antigravity starts in the right directory when its path contains `#`, refuses settings with data after the JSON object, and writes through a symlinked settings file.
- `ssh` and `exec` return 0 when a command succeeds without reading all its input. They failed with `EOF`, and `attach` reconnected after a clean exit.
- `attach` stops when the machine refuses the session instead of reconnecting forever, forwards a resize made while it connects, and uses the real window size on Windows.
- Cancelled commands and `logs` followers no longer keep running on cloud machines. Closing a connection to one that no longer answers can take 2 seconds longer.
- SSH: a revoked or no longer offered host key, a login refused for too many keys and a declined ssh-agent prompt fail at once instead of being retried. Agent logins work when the machine takes more than 45 seconds to come up, and Ctrl-C and probe timeouts apply while ssh-agent is not answering.
- Ctrl-C exits 130 while Sortie runs `git`, `gh`, `bun`, a provider or Antigravity.
- Ctrl-C in an attached workload records its exit status, keeps its last output and releases the cloud VM. During the toolchain install it ends the run without starting Gauntlet.
- Setup and healthcheck scripts no longer skip the lines after a command that reads standard input, and a script cut off by a lost connection does not run.
- Setup ignores a commented-out `minimum_zig_version`. Except on Grok, Gauntlet launches refuse a repository named like one of the session's files, such as `bin`, before a machine starts. Its checkout overwrote them. A launch that tmux refuses shows tmux's message.
- `compose scale` removes sessions above a pool `max` that was lowered since the last scale. Removing one retained predecessor no longer blocks its slot as conflicting, rolling updates no longer count against `max_replacements`, and an idle removal interrupted after the wipe completes on the next pass.
- Compose commands that launch nothing work after a setup script, `lock` file or `profile_lock` changes. `reconcile --watch` skips a pass while another command holds the project lock.
- A monitor starts while another command checks its status, and ends when its session is removed. TTLs and timeouts could go unenforced.
- Stopping or removing a session kills the `buildkit` container, and for `bench` and `geekbench` restores `vm.max_map_count` and removes temporary files. The `postgres` profile recovers from a machine crash during its first initialization, and `docker` starts an installed Docker on systemd distributions without a `service` command.
- `cp`, `run --upload` and archives keep file modification times. They were all dated 1970. `cp`, `sync` and artifact transfers show the remote error, and `cp` accepts remote paths containing a backslash.
- An interrupted `sync` removes its staged file, a build cache that a concurrent `cache-save` replaced is restored, and `archive prune` lists the snapshots it removed before an error.
- Managed Nomad: `job wait` rides out a brief failure of the ownership check and shows its cause, the binary is flushed to disk before it is installed, `SORTIE_NOMAD_TLS_DIR` accepts `${` and `%{`, and on Linux Nomad stops when its supervisor is killed.
- `update` no longer replaces a `go install ...@main` build with the older last release, and a release of an older tag is not marked as the latest.
- Commands with a relative `XDG_STATE_HOME` are refused even when a remote command or option value contains `-h`. Option values are not mistaken for the global `-o`, and `compose init`, `watch`, `rolling-update` and `template` read `-h` after an option that takes a value as that value.
- `doctor` reads `SORTIE_NOMAD_MODE` as launches do, does not hang on a FIFO beside the SSH key, says that `rm --force AGENT` deletes the conversation, and no longer suggests it for an agent in an unrecognized state.
- `journal` lists the readable operations when one record is corrupt. `recover` fails when the machine has no run log, instead of naming one that was not saved. `exec` refuses a blank command.
- `diagnose` bundles record `custom` instead of the manifest's `profile_name`. Completion offers no options after `compose template ls`. The schema's `x-remote-exit-status` note names `exec` and managed runs.
- GitHub origins with user info, a port or another host case are recognized. Branch names that git refuses, blank filler characters in names, hosts and users, and cache paths that are not UTF-8 are refused before launch.
- Errors redact a quoted home path and stay readable with `HOME=/`. A FIFO given as a key, script or import file is refused instead of hanging.
- `scripts/grok-headscale-forward.sh` accepts an address file without a final newline.
- `exec`, `ssh COMMAND`, `logs` and `diff` fail when the connection is lost before the end of the output. They could return the command's status with the output cut off.
- Ctrl-C during `rm` no longer forgets sessions whose machine was not checked. `rm` and `stop` end a script that replaced itself with `exec`, and `rm` finishes after a failed provider launch whose machine is already gone.
- `rm` of a `k0s` session runs `k0s reset` even when the worker is still stopping. `k0s` and `ghrunner` with `--workdir` keep the join token, log and runner name in the session.
- `exec` tasks run on workers of the `nomad` profile, which installs `unzip` without waiting for an answer.
- Ctrl-C in the first moment of a script profile no longer leaves the cloud VM running without an exit status. A failed launch shows the end of a long profile log.
- Repositories with `Cargo.toml` and no `rust-toolchain` file get the stable Rust toolchain.
- Grok: the agent ID is saved before the VM is requested, so `sortie rm --force ID` releases a launch that crashed or lost Grok's reply. A launch that Grok refuses no longer leaves a session that holds a Compose or budget slot.
- A command without a session ID stays in the current repository when git is missing, interrupted or refuses the repository. It could pick another repository's only session, also for `rm`. Outside a repository it refuses when a session file cannot be read.
- Launches accept a pushed branch whose upstream is another branch, such as `origin/main`. Restored sessions are found from checkouts whose origin uses `insteadOf` or several URLs.
- Saving sessions works on Windows. Errors about stray files in the session store name the file.
- `compose wait` no longer confirms a collection if the session restarted while its results were copied, skips results it already collected and finishes a partial collection when run again.
- `compose rolling-update` keeps the old worker if its replacement is removed before it is recorded. `compose scale` and `compose watch` handle a worker launched in a slot that was scaled down before, and the 256 replica limit counts only active replicas.
- `--restart=on-failure` no longer restarts a worker that was replaced or is being removed. `stop`, `start` and `restart` work again after a reboot or kill interrupted one of them.
- `nomad stop` ends a server whose supervisor was killed, and `nomad start` refuses new TLS or ACL settings while the server runs.
- `cp` and `sync` remove their staged files after a dropped connection if the machine can be reached again. Downloads from macOS hosts leave out extended attributes, which made them fail. `cp` downloads single files to drives without hard links.
- `cp --resume` uploads into setgid directories and says when its destination exists or another copy is running.
- `--rendezvous=gitref` works with a repository nothing was pushed to yet, and `rm` no longer fails on it. GitHub calls retry on a secondary rate limit that arrives without a `Retry-After` header, and wait up to a minute after any rate limit, as GitHub asks. They retried after 30 seconds.
- `--host` and provider addresses accept a bracketed IPv6 address without a port. `provider` launches use the first plain ssh-agent key and skip certificates.
- Under `-o json`, every command reports a failed write to stdout as kind `io`. Most reported `internal`.
- `doctor` fails for a repository whose name a Gauntlet launch refuses, and names the missing git `user.name` and `user.email` when neither is set.
- An Antigravity shell launch that runs out of time says where to read the agent's reply. `scripts/grok-keepalive.sh` stops on Ctrl-C during a poll.
- `wait` no longer fails with "no run on the machine" while `stop` or `restart` works on the session, and reads the recorded exit status when a `--ttl` monitor removes the session between two polls. `ls` and `status` report such a run as running.
- `sortie stop` during the wait before a restart ends the retries of `--restart=on-failure`. The monitor started the workload again.
- `stop` and `restart` no longer fail with "profile still running" in containers whose first process does not reap ended processes, or when another process has the old PID after a reboot.
- `rm --force` stops at an interrupt before the wipe. It recorded work as unchecked or dropped that was still on the machine.
- Ctrl-C ends `run` and `doctor` at once while an ssh-agent does not answer. `doctor --backend=provider` refuses an agent that holds only certificates, as the launch does.
- `inspect --format` and `ls --format` treat an absent field as empty, so `{{if .Name}}` and `eq` work on optional fields. They printed `<nil>`, were always true or failed.
- `doctor --all` lists the default rendezvous, and `diagnose` bundles name the `ntfy` one instead of leaving it empty.
- Pressing Ctrl-C again while an interrupted `gauntlet` run ends no longer loses its exit status. An env file key named `line` reaches the workload. It arrived empty.
- Cloud VMs install a default Rust toolchain when `rust-toolchain.toml` names no channel. Cargo and the Grok Build failed.
- `cp --resume` uploads into directories with a default ACL, and shows the machine's own error, such as a full disk.
- A failed launch no longer redacts env values of up to 3 bytes. `DEBUG=1` made every address and ID in the message unreadable.

## 0.32.0

### Breaking

- `prune` previews by default like `cache prune`, `system prune` and `archive prune`; pass `--yes` (`-y`) to forget sessions. On every preview-by-default command, `--dry-run=false` without `--yes` is a usage error.
- `run`, `compose`, `reconcile` and `compose template save` refuse arguments that a built-in profile does not take, and missing ones that `blender`, `buildkit` and `ray` need, before a machine starts. The profile script refused them only on the started machine. `bench` and `geekbench` ignored extra arguments and now refuse them too.
- `run --parallel` without `--replicas`, `reconcile --interval` without `--watch`, `compose watch --once --interval`, and options that do not apply to the chosen `compose`, `compose template` or `batch` action (such as `--yes` on `compose ps` or `batch stop`, `--dry-run` on `compose events` or `compose template ls`, and `--follow=false` on `compose ps`) are usage errors.
- `manager` refuses `-o json` with a usage error instead of streaming plain text.
- An empty `--format=` for `ls` and `inspect`, negative zero for `budget --daily-hours`, and non-lowercase or malformed `lock` digests in `sortie.yaml` are usage errors.
- An unknown `context` name exits 1 (`not_found`), and an existing Compose manifest or template name, a `compose watch` service without sessions, rolling-update capacity limits, unsupported supervisor startup platforms and a session that `keepalive` does not support exit 1, not 2.
- `run --dry-run` without `--replicas` names no `replica-1`: text starts with "would", and the JSON `target` is the session name or the profile.
- `session export` writes `"gauntlet"` instead of `""` for Gauntlet sessions, and `session` declares `effects: non_idempotent`.
- Schema: `cp` calls its second operand `DEST`, `port` makes `ID` optional, `run --publish` is a list, `compose` lists `--detach` with `-d`, session-less commands omit `not_found`, and `history`, `journal` and `archive` declare `cardinality: bounded`.

### Added

- Durations accept days, such as `7d` or `1d12h`, in every option, `sortie.yaml` and `SORTIE_NOMAD_IDLE`.
- `run --publish` can be repeated. Only the last port was forwarded.
- `port` accepts `LOCAL:REMOTE` without an ID to select the default session, and logs underlying SSH errors when reconnecting or forwarding fails.
- `run` accepts attached and grouped short options (`-p80:80`, `-dp 80:80`), one-dash long options (`-label=a=b`) and values for booleans (`--rm=true`), as other commands do. `-ojson` works before the command.
- `batch -l`, `doctor -a`, `compose up --detach` and `prune --yes` (`-y`). `node drain` and `job logs --alloc` accept uppercase UUIDs.
- Help shows defaults and what a value is, such as `--daily-hours=HOURS`, wraps long text, and describes every built-in profile in `help profile NAME`. The overview lists `SORTIE_HOST`, `XDG_CONFIG_HOME` and the `SORTIE_NOMAD_*` variables.

### Fixed

- `run --download` and Compose manifests check local destinations before launch, resolving symlinks in existing ancestors so aliased or overlapping paths and broken ancestor symlinks fail before provisioning. `run --upload`, `cp`, `sync`, `export`, `compose watch`, `job run` and `update` validate local inputs/destinations before provisioning, dialing or downloading.
- `history` and `events --since 0s` filter from now instead of returning all history.
- Valued flags followed by `-h`/`--help` (such as `inspect --format -h` or `history --since -h`) keep their value instead of printing help, and `--` before `batch` or `compose` actions stops flag parsing for trailing tokens.
- `doctor` validates `--profile` against built-in profiles (preventing flag injection via `--profile=--help`), refuses empty `--host=`/`--provider=` under `--all`, and falls back to `$SORTIE_HOST` and `config.yaml` in `--all`.
- Errors name the option or argument that is wrong and what it accepts, instead of listing every rule of the command. Misplaced options say where they belong, `run --profile` and `node drain NAME` suggest the right invocation, and usage errors point to the command's help.
- `batch … exec` passes `-o json` in the remote command on, while `run -w /tmp -o json` and `batch -l exec -o json` still catch misplaced `-o`.
- `export` and `artifacts pull` work when local `DEST` contains `:`. `budget` with no flags no longer creates `budget/` on disk. `system prune-boot` no longer requires `XDG_CACHE_HOME` or `XDG_STATE_HOME`. `update -o json` suppresses plain-text token warnings on stderr and reports `update_available: true` when updating.
- A missing Compose template no longer suggests `compose init`, `compose --yes down` with no sessions writes no fleet state, `compose init` folds `--backend` case and validates flags before checking file existence, and `inventory` handles CRLF output.
- Help for `--backend`, `--host` and `--provider` names the `config.yaml` context among the defaults.

## 0.31.0

### Breaking

- Print one line for a bad flag, with the flag, a near match and the command's help, instead of the full usage text. Commands without flags now name an unknown flag instead of calling it an invalid session ID.
- An operand that starts with `-` needs `--` before it, for example `export -- ID -out`. `run` and `batch exec` command lines are unchanged.
- An empty session ID, such as a script's unset `"$ID"`, is a usage error for every command. Most used the default session.
- The first word after `exec` or `ssh` must name a session. A word that matched none, such as a mistyped name, ran as a command on the default session. For that session use `sortie exec -- COMMAND` or `sortie ssh -- COMMAND`.
- An empty destination or value is a usage error for `skill install`, `export`, `artifacts pull`, and `--file` and `--template` of `compose`, `config` and `reconcile`. `skill install` and `--template` fell back to a default. The others failed later.
- `wait --timeout` exits 124 with the error kind `timeout` when the time runs out. It exited 1 as `internal`.
- `ls`, `prune`, `supervisor status` and the cache and system prunes print their empty message on stderr.
- `batch --label` can be repeated and every label must match. Only the last one counted.
- `run --dry-run` refuses what the real run refuses: a name in use, replicas without `-d`, an unusable SSH key, failed repository checks.
- `pull` on a session without Gauntlet, and `inspect --format json`, are usage errors.
- `ls` prints "no matching sessions" when its filters exclude every session. `compose template ls` prints one name per line. `system df` aligns its columns with spaces.

### Added

- `run --rendezvous=boot` starts SSH from the repository's Grok environment before the agent acts. Eleven trials were ready in 19 to 25 s, against a median of 43 s. Opt-in, Grok only. `system prune-boot` removes it. See [boot](docs/rendezvous/boot.md).
- `history`, `events`, `journal` and `logs --saved` accept session names. They took only numeric IDs.
- `health`, `snapshot` and `diagnose` default to the current session, as `status` and `logs` do.
- `compose`, `batch`, `cp` and `keepalive` accept options after their operands. `batch exec` still needs them first and refuses a misplaced one. `-f` selects the manifest for `compose`, `config` and `reconcile`.
- `-y` for every `--yes`, `--dry-run` for `cache`, `system` and `archive prune`, `events -f`, `job logs --follow` and `cp --recursive`.
- `run -dit`, `run --tty` and `run --interactive`, and attached values such as `logs -n3`.
- `--help` works after other arguments. Generated help shows which flags take a value and which session a command uses without an ID.
- `dry_run` in the JSON of `batch`, `compose`, `reconcile`, `run --replicas`, `run --dry-run`, `rm --dry-run` and `prune --dry-run`. `required` on schema arguments.
- `help profile`, `help backend` and `help rendezvous` list the names they take.
- Say when a listing is empty and when every service already has a session on `compose up`. Suggest a near match for a mistyped `run` flag.
- Shell completion for `ps` and `list` flags, flags after operands, `compose`, `batch` and `skill` actions, and `NAME:` operands of `cp`. After an action it offers only that action's flags, and `lock` only script profiles.

### Fixed

- Never ask a Grok agent to hold its VM again after it declined, or when its reply cannot be read. `status`, `wait` and an attached session warn instead, once per command for a decline.
- Shell completion in Bash, Zsh and Fish falls back to file names. Loading it had turned them off for `cp`, `compose -f` and `run ./script`. Bash also completes after words containing `:` or `@`, such as `--host user@host:22`. PowerShell also completes files after `--option=` and beside `NAME:`.
- `compose down`, `scale` and `restart` report a bad operand or manifest before asking for `--yes`. A bad profile or option in a manifest names its service.
- `compose logs -f SERVICE` explains that it prints a snapshot.
- The schema and reference no longer call required session IDs optional.
- Group the command overview by task. Its first section mixed unrelated commands.
- `sortie pause` suggests `stop` instead of `prune`.
- Missing saved and Nomad logs name the command to run. Invalid Compose and configuration files name the line. Durations given in days name the accepted units.

## 0.30.0

### Breaking

- `ls` shows the launch profile after the ID, days for ages over 24 hours and `-` for sessions without a repository.
- `run -d` prints the session ID on stdout, and `rm` prints each removed ID.
- Print several failures as one line each. `prune` reports how many sessions it kept, and text previews no longer show an exit code.

### Added

- `run --setup=FILE` runs local Bash scripts on the machine before the profile, as Compose `setup` does.
- Wait for cloud-init on `provider` machines before uploads, setup and launch. The provider guide has a cloud-init recipe.
- `rm`, `start`, `stop`, `restart` and `resume` accept several IDs or names. One that fails does not stop the rest.
- Docker spellings: `rm -f`, `logs -n`, `inspect -f`, `stats -a`, `exec -it`, `run -it`, `sortie -v` and combined flags such as `ps -aq`. `rm`, `logs`, `wait`, `stats` and `inspect` accept options after the ID.
- `ps --format TEMPLATE` prints each session through a Go template.
- Suggest a near match for a mistyped profile and the Sortie command for words such as `kill` and `delete`. Errors about Compose and batch actions list the valid ones, and a missing `sortie.yaml` names `sortie compose init`.

### Fixed

- Fail at once when DNS does not know the `ssh` backend's host, unless `--connect-attempts` is set. Such a launch retried for half a minute.
- Leave no session behind when a launch never reached the machine.
- Refuse `rm ""`, which removed the default session when a script's variable was empty.

## 0.29.0

### Breaking

- Remove a session at its `--ttl` even when an earlier `--timeout` stopped the workload. Such sessions were kept indefinitely. Removal still refuses unsaved work, and a foreground run with `--download` keeps its session.

### Fixed

- Stop uploads (`cp`, `sync`, `run --upload`, launch files) only after two minutes without progress. The former limit ended any upload at two minutes in total.
- Let remote checksums of large files in `cp`, `sync` and launch, and `rm`'s check for unsaved work, run longer than two minutes.
- Keep an SSH connection while the machine still sends data. A slow link carrying a large transfer delayed keepalive replies and could be closed as dead.
- End `pull`, release downloads and the managed Nomad download for lack of progress, not total time. Allow `pull` 15 minutes to fetch a large bundle into the local repository, up from one.
- Apply the documented startup limit to setup scripts, clones, profile launch and rolling replacements. Shorter hidden limits (15 and 30 minutes) ended slow setups early. Removing a replaced session no longer stops at five minutes.
- Let toolchain, k0s, Nomad, Paseo, runner, Tailcat and Tailscale downloads on the machine continue on slow links. Each stops after 60 seconds below 1 KiB/s.
- Accept any amount of provider diagnostic output, keep its last line in errors and tolerate background processes that outlive the provider.
- Release the budget reservation when a provider, Antigravity or a logged-out Grok launch fails before creation. Finish checking a lost Grok launch reply after Ctrl-C and name the agent when the result is unknown.
- Use the proxy environment variables for GitHub, ntfy and Grok requests. Retry GitHub rate limits, and poll a Git ref rendezvous less often as the wait grows.
- Let Ctrl-C end the wait for another launch's Antigravity trust or Grok environment lock. Keep cached releases fetched within a day, which this or another launch may still need.
- Check detached commits, every stash and linked worktrees before `rm` clears a checkout. `pull` now saves them, and never overwrites a branch named `wip`.
- Save pulled refs durably from a linked worktree. Keep hard-linked files in directory downloads.
- Report a full local disk during a download at once instead of waiting for the remote command. Remove remote temporary files after an interrupted `cp` or `sync`.
- Keep `wait` running through SSH outages shorter than five minutes. A `--timeout` or TTL is now the only limit while it applies.
- Continue a TTL removal when the workload does not stop cleanly. Clear root-owned session files where passwordless `sudo` is available.
- Show output from failed setup scripts. Skip damaged history records with a warning.
- Retry a monitor's failed stop or removal for about two hours. Previously one unreachable moment left the workload running past its deadline.
- Stream `job logs` without a time limit and list jobs with thousands of allocations. Ride out short Nomad outages in `job wait` and worker registration.
- Start restart and publish monitors for rolling replacements. Hold a reconciled slot while its restart monitor is running, and probe slots concurrently.
- Let Ctrl-C end the wait for the managed Nomad or update lock. Check fleet uploads without reading every file twice. Release the Nomad lock before `job` and `node` print.
- Keep the previous remote file when an upload is cut short.
- Keep the first input typed after `attach` reconnects. Let Ctrl-C end a wait for a silent SSH server or an ssh-agent key that needs a touch.
- Accept servers trusted through a `@cert-authority` line in `known_hosts`.
- Refuse to launch when `origin` lacks the branch's commits, even if another remote has them.
- Copy repository symlinks such as `CLAUDE.md` into the machine's checkout whatever their target. Skip the Node download when the pinned version is installed.
- Keep a `rename` made during a launch. Launch named sessions beside a corrupt session file and after a killed launch left its name lock.
- Stop `sortie-git-safe.sh` from running pager and signature programs named by the repository.

### Documentation

- Record the Grok Ultra test that verified at least 905 concurrent VMs over SSH.

## 0.28.1

### Fixed

- Recover a running VM after a lost launch reply without starting a second machine. Release budget reservations when a launch fails before creation or the provider confirms a plan limit.
- Check up to eight sessions concurrently in `keepalive`, skip duplicate targets and stop following a session when its ID is reused.
- Include `code-server` sessions in recovery scans.
- Reject conflicting SSH addresses within a single report and oversized tailnet replies. Report address timeouts consistently.
- Retain failed Git ref deletions for cleanup and report invalid address commits immediately.
- Sync launch and release markers without waiting for unrelated filesystems where supported. Report a failed VM release request accurately.

## 0.28.0

### Fixed

- Retry Grok SSH bootstrap without replaying extra setup instructions. Keepalive resumes the final wait command and continues monitoring other sessions after one is removed.
- Require the SSH bootstrap lock before touching the tunnel state and distinguish a bootstrap failure from an explicit refusal.
- Confirm an ambiguous Grok follow-up only when the agent is active, for both bootstrap retries and keepalive.
- Confirm whether Grok archived or deleted a conversation after an ambiguous response without resending the request.

- Limit each Grok startup status check, including retries, to five seconds so slow status requests cannot block address polling for minutes. Launch deadline errors report empty and failed address polls and time spent checking status.

## 0.27.0

### Fixed

- Bound launch through readiness to 15 minutes for shell and one hour for other profiles. Report the timed-out phase and give rollback its own two-minute budget. Cloud status checks now share the address deadline.

## 0.26.0

### Fixed

- Sole Grok launches now send the SSH bootstrap immediately, so a VM booted from an older snapshot can connect without waiting for a missing hold script.

## 0.25.1

### Fixed

- Grok retries SSH bootstrap when the agent reports `FAILED` followed by an explanation. Cloud launches allow 30 minutes for the SSH address to arrive.

## 0.25.0

### Fixed

- Grok launches stop on reported SSH setup refusals. Early failures show the provider status and wait time, and distinguish an empty conversation from a failed lookup.

## 0.24.0

### Changed

- The reorganized quickstart explains Compose manifests and custom `Sortiefile` paths. New diagrams show how Compose handles downloads, how Nomad workers register, and how `sortie port` connects to services.

## 0.23.0

### Changed

- Honor exact .bun-version pins during cloud setup and shorten the boot terminal prompt.

- Reuse one SSH connection across wait polls and share the reachability check with workload status on SSH servers.

## 0.22.0

### Added

- `sortie manager` runs the latest Sortie Manager release locally and opens the browser when ready.

## 0.21.0

### Fixed

- Reserve predecessor session IDs across rolling updates so fast replacements cannot reuse a removed replica's directory.
- Validate documentation links when the repository path includes a symlink, including macOS temporary directories.
- Support Bash 3.2 when launching an image without a pull policy. Use GNU mv in macOS copy tests and preserve the working directory in profile fixtures.

## 0.20.0

### Changed

- Reject Tailnet rendezvous on Antigravity before provisioning in the CLI and live test matrix.

- Start a persistent single-node Nomad server on demand for managed workers or `sortie nomad start`. Stop it after the idle timeout. Existing `NOMAD_SERVERS` launches stay external. Inspect the managed server with `nomad status` and `nomad logs`. Use `nomad stop` when idle or `drain ID` to request allocation migration from a verified worker.

- Add the `paseo` profile using the latest stable maci0/paseo-bun release at every start. Enable node and allocation Prometheus metrics on Nomad clients.

- Grok: the environment's `install` command also caches the pinned tailcat and Tailscale tarballs in the Build, so the boot copies them instead of downloading (checksums still checked).

### Fixed

- Raise loopback in the Ray namespace before dropping temporary capabilities. Remove ordinary download staging files before streaming.

- A log snapshot immediately after detached launch can read an empty log before the first line arrives.

- Grok environment Builds failed (`INSTALL_FAILED`) in repositories with shell scripts: `toolchains.sh` installed shellcheck before any `apt-get update`, and the VM image has no package lists. It now updates them and retries.

### Added

- Create manifests with `compose init`, sync sources with `compose watch` and preview health-checked replacements with `compose rolling-update`. Apply with `--yes`.
- Pin launcher bytes with `lock PROFILE` and Compose `profile_lock`. Paseo still fetches the latest stable release.
- Track UTC-day reservations and limit new managed launches with `budget`. Existing machines continue running.
- Resume regular-file transfers with `cp --resume`, monitor resources with `stats --watch` and export private support metadata with `diagnose ID`.
- Inspect interrupted provisioning and cleanup with `journal`. Removal retries skip confirmed releases.

- Compose scaling, bounded worker pools, templates, setup scripts, dependency checks, readiness checks, restart policies and cache restoration.
- Job submission, logs, waiting, node statistics, optional Nomad TLS and ACL settings, and worker draining.
- Session snapshots, export, SSH import and private backup recovery. Add system storage reports, orphan inspection, incremental sync and artifact retention.
- Opt-in supervisor startup, retry budgets, reconnecting forwards, inspect templates, configuration checks and dynamic completion.
- BuildKit, Dev Container, JupyterLab, Ollama, vLLM, Ray, Redis, PostgreSQL, Playwright and code-server profiles.
- Embedded skill installation, generated command documentation, example manifests and an opt-in live test matrix.

- The `docker` profile installs and starts Docker Engine on a worker and verifies local daemon readiness.
- Named and labeled sessions, filtered `ps`, read-only `inspect`, profile discovery, shell completion and command examples.
- Verified SSH transfers, run inputs and outputs, artifacts, log snapshots, saved logs, local history and recovery scans.
- Workload controls, foreground timeouts and cleanup, Linux statistics, port forwarding, bounded batches, replicas and Compose manifests.
- Unix workload supervision for `run -d` with `--ttl`, `--timeout`, `--publish` or `--supervise`. Use `supervisor status` to inspect monitors and `supervisor start` to restart them.
- Persistent backend defaults and named contexts. Explicit launch options and Compose service fields override the environment and saved defaults.
- `health ID` for workload readiness over SSH and `reconcile` for opt-in Compose worker replacement.
- `doctor --all` for broader launch diagnostics and `cache ls` and `cache prune` for verified release downloads.
- Session, backend and profile resource attributes for workers with a configured OTLP endpoint.
- `run --rendezvous=tailnet` (grok): the VM joins your tailnet with a `TS_AUTHKEY` Grok runtime secret and serves its tailcat address over Tailscale Serve; sortie reads it by MagicDNS name. See `docs/rendezvous/tailnet.md`.
- `exec [ID] [--] COMMAND...`: run one command on the machine and exit with its status, like `docker exec`. Unlike `ssh` it never opens a shell. `ssh ID -- COMMAND` now also works.
- `run --rendezvous=gitref` (grok, agy): the VM reports its tailcat address by pushing `refs/sortie/<topic>` to the session's private GitHub repository instead of posting to ntfy. Preflight checks the GitHub origin, local token and private visibility for every cloud profile. See [rendezvous providers](docs/rendezvous/README.md).

## 0.19.0

### Added

- A repository can ship `.sortie/install.sh`: on a cloud VM it runs before gauntlet in place of sortie's toolchain detection.
- `ghrunner` profile: a GitHub Actions self-hosted runner, ephemeral unless `GH_RUNNER_EPHEMERAL=0`, in a rootless Podman container owned by an unprivileged `sortie-runner` user. Needs `GH_RUNNER_URL` and a registration token in `GH_RUNNER_TOKEN`.

### Changed

- Cloud VMs install the repository's pinned toolchains with a script (`toolchains.sh`, run by `run.sh` and, on Grok, as the environment's install command so Builds keep them) instead of asking the cloud agent to read the repository and install them. The agent no longer writes `~/.sortie-ready`, and `run.sh` no longer waits up to 45 min for it. A gauntlet VM boot took the agent 22 to 50 tool calls, each resending its whole context; it now takes the bootstrap and the hold.
- On Grok, when the boot terminal is deployed, the launch prompt is one command (599 bytes, was 3,876): the terminal writes a hold script that waits for its address and then for release, and the agent runs it. The full prompt is sent as a follow-up if the terminal did not run. The full prompt, still used by Antigravity, drops step 2 unless `--message` is given.

### Fixed

- `TestAgyLaunchedSessionIsFound` unsets `TMUX`. Inside a tmux pane, tmux used that socket over the test's `TMUX_TMPDIR`, so a gauntlet review that ran `make check` on sortie killed the tmux server hosting its own run.

- The geekbench profile raises `vm.max_map_count` to 262144 for the run and restores it, since Geekbench 6.7.1 crashed at the kernel default. An unlicensed run, which prints only its result URL, is a result instead of an error.
- `rm` on a k0s session stops the worker and runs `k0s reset`, so no pod containers or k0s containerd keep running on a machine that outlives the session (an SSH server). k0s logs go straight to the run log, and an orphaned containerd can no longer hold the host lock.
- `make cross` without `python3` on PATH now names the missing prerequisite up front, like `make test`, `make race` and `make check`, instead of five `python3: not found` lines from the per-target timing summaries.

## 0.18.0

### Changed

- Shorter source comments and docs. No behavior change.

## 0.17.0

### Breaking

- `up` is replaced by `run [OPTIONS] PROFILE [ARGS...]`: the profile is a required positional argument, options go before it and arguments after it go to the profile. `sortie up` exits with a usage error naming the new form. `-e NAME` copies `NAME` from your environment into the env file.

### Added

- `ls -o json` items carry `dir`, the local checkout `pull` writes into, and `host`, the machine's `host:port` when sortie reaches it over SSH (`null` for a tailcat relay, whose address is a credential), so a dashboard can group machines by host and show where work lands.
- `--env-file` works with the gauntlet profile: its `NAME=VALUE` lines are exported into gauntlet's environment, for settings such as `OTEL_EXPORTER_OTLP_ENDPOINT`; gauntlet runs by its absolute path, so a `PATH` key cannot swap in another binary.

### Changed

- Clarify self-update messages on Windows and when the running build is ahead of the latest release.
- Check every Geekbench download redirect before contacting its destination.
- Update the Go toolchain to 1.27.5, `golang.org/x/net` to v0.64.0 and `github.com/pkg/sftp` to v1.13.13 for security fixes.
- The Nomad profile omits env-file values from validation errors and the startup log.
- `ls` no longer dials each running cloud machine to re-read its installed versions; it shows the versions recorded at launch. The ssh backend still refreshes them over the status connection it already opens. On a Grok fleet this drops `ls` from one relay SSH dial per running machine (~4 s each) to the status calls alone.

## 0.16.0

### Added

- The `blender` profile renders a frame range on each worker to a shared PNG sequence.

### Breaking

- `rm` permanently deletes Grok conversations after releasing their VMs.

## 0.15.1

### Fixed

- `ls` reads one Grok status snapshot for fleets larger than eight sessions. Missing statuses appear as `unknown`.

## 0.15.0

### Added

- An unknown command names the command one or two edits away (`unknown command; did you mean "status"?`) on the top level, `help CMD` and `schema CMD`; the token typed is never echoed.
- `up` checks a script profile's env-file contract before it provisions: `k0s` needs `K0S_TOKEN`, `nomad` needs `NOMAD_SERVERS`, and `bench`/`geekbench` need both `GEEKBENCH_LICENSE_EMAIL` and `GEEKBENCH_KEY` or neither, so a missing key fails locally instead of as exit 2 on the machine. A leading UTF-8 BOM in `--env-file` is dropped before the check and the upload.

### Changed

- Clarify self-update messages on Windows and when the running build is ahead of the latest release.
- `up` reads `git status --porcelain=v2` up to the first path entry once the branch headers are in, instead of walking every entry of a large dirty tree.
- `doctor`'s probes that leave the machine (GitHub token, git repo and identity, the Grok agent list, the SSH server probe) run concurrently with its local checks, so it waits for the slowest probe instead of their sum.
- A session record whose `host_key` names any backend but `provider` is refused at load: only the provider backend writes one, and a pin replaces the `~/.ssh/known_hosts` check.
- `prune` probes stored sessions through the same bounded worker pool as `ls`, and `doctor` reads the prompts of sortie's live Grok agents concurrently, so neither adds one provider round trip per session or agent to its run time.
- A script profile's uploads run concurrently like `install`'s, a pull whose machine has nothing
  new deletes the whole `refs/remotes/sortie-ID` namespace in one `git update-ref --stdin`
  transaction instead of a process per ref, and the profile list is built once, not on every
  loaded session.
- The registered backend list is built per call instead of cached behind a `sync.Once`, the GitHub client's test override is one retry policy instead of a count beside it, and a remote run goes through `vm.RunCtx` alone; `TERM` validation tests only the whitespace `textbound.HasControl` does not already cover.
- An env file is validated and read in one pass, and `vm` releases its tailcat client through `io.Closer` instead of a one-method interface with a wrapper.
- `ls` and its `list` alias share one help body, the pull's ref sync sorts directories with `slices.SortFunc` and stats `packed-refs` directly, and `rm --force`'s two unverified-removal arms go through one evidence writer.
- The `bench` report names the UTC time it started, the CPU model, the load average before and after its timed steps,
  the `python3` version, the SHA-256 implementation and the `curl` behind its HTTPS rate, so a
  saved rate is read against the machine and library behind it instead of as a provider
  difference alone. Its all-vCPU hash
  rate covers the workers' own hashing, not pool and thread start-up, and it names the busy and
  stolen CPU-seconds inside its timed steps and across its Geekbench run, which a minute-long load average cannot show.
- `up` and `doctor` read the branch, its upstream, the commits ahead of it and whether the tree is
  dirty from one `git status --porcelain=v2` process, in place of three more `rev-parse`/`rev-list`
  runs; a `branch.ab` ahead count it cannot parse refuses the run instead of reading as up to date.
- A session file's no-follow open reuses `textbound.OpenNoFollowRegular`, `rm`'s two unverified-removal arms share one `.dropped` writer, and the cloud prompt's base-URL rejection is one error value.
- `make release` builds the four `dist/` binaries concurrently, as `make cross` does, so a tag's
  pipeline waits for the slowest target instead of their sum; a failed or killed target still
  stops the run before `LICENSE` and the SBOM are copied.
- The Zig install un-xz's the tarball once into a temp file beside the extract directory, and both
  listing gates and the extraction read that, so a ~300 MB tree is decompressed once instead of
  three times (`tar -tJf` 228 ms against `tar -tf` 33 ms on a 29 MB archive). Without a working
  `xz`, the install keeps the three `tar -J` passes instead of failing.
- `httpguard.SameHost` drops the previous-`CheckRedirect` parameter every caller passed nil, and the asset download's redirect cap is `httpguard.MaxRedirects` rather than a second `10`; `ls` fills a blank version column through `cmp.Or` instead of a helper.
- The Grok env mark renders its 128 whitespace bits straight into a byte array, with no `%b` format and no `strings.NewReplacer` built per call, and a session path's `..` check scans for the component instead of splitting the path into a slice per load.
- `textbound.SingleLine` collapses newlines with `strings.ReplaceAll`, which already returns its input unchanged when no newline is present, instead of a package-level `strings.NewReplacer` beside a hand-written fast path.
- A repo lookup decides the restored-session fallback from the stat pass beside it, so reading the origin remote's two `git` processes happens only when every recorded session `Dir` is gone.

### Fixed

- The `bench` profile's `df` facts fall back to `f_bsize` when a mount reports `f_frsize` 0, so a `/var/tmp` on such a filesystem no longer saves a real disk as 0 total and 0 free bytes.
- The `bench` profile names a Geekbench step that fails with any error in its `errors` like any other step, so the CPU, memory, disk and HTTPS numbers measured before it still print instead of a traceback with no report line.
- A `bench` Geekbench run that exits non-zero keeps no score: a score it printed is a partial
  number of a step that did not finish, dropped as every other failed step's metrics are.
- The `bench` profile names a `/proc/loadavg` reading of `nan` or `inf` and leaves it out, so the saved report holds no bare `NaN`/`Infinity`, which no JSON reader accepts, and leaves out a line with fewer than three numbers instead of saving the 5- and 15-minute values in the 1- and 5-minute positions.
- The `bench` profile's busy and stolen CPU-seconds are refused when `/proc/stat`'s counters restarted between its two readings even though busy and steal both rose, so a reboot inside the timed steps no longer reads as another tenant's work in the saved numbers.
- A trust-lock stale break holds a `<lock>.break` claim as an OS file lock, released by the kernel if the breaker dies, so two waiters can no longer remove each other's fresh lock and leave two holders writing one Grok environment or trust file.
- `rm`'s work check queries a SHA-256 repository's 64-digit commit and tree ids like 40-digit ones, so work `pull` already fetched no longer reads as machine-only and plain `rm` removes the session.
- An upload interrupted by cancellation or a dropped connection no longer leaves its staged `.sortie-upload-*` temp in the session directory: the remote shell's EXIT trap removes it, where the local cleanup needed the connection cancellation had just closed.
- `rm`'s work check counts commits, not the `<tree> uncommitted changes` marker line beside them, so a machine with exactly 4096 not-on-remote commits and uncommitted changes is listed, refused for its work and its SHAs recorded under `--force`, instead of read as over the cap and recorded as `unchecked:`.
- Under `-o json`, a flag-parse error from `wait`, `rm` or `update` prints only the error envelope, naming the bad flag, instead of the flag package's usage prose before it; `-o`/`--output` after the command names itself a global flag and its place (`sortie -o json ls`) instead of failing as unknown.
- `sortie schema` declares `io` and the kinds every command reports (`usage`, `io`, `interrupted`, `internal`); `sortie schema list` prints `ls`'s entry.
- A `go install .../cmd/sortie@vX.Y.Z` binary reports the module version instead of `dev`, so its sessions record their launcher and `update` compares the right version; the release job fails when the shipped binary's `version` disagrees with the tag.
- The `bench` profile accepts an HTTPS rate only for an HTTP 200 response of exactly 20,873,516 bytes. It records skipped HTTPS in `skipped`, reports the Python 3.9+ requirement before running, preserves U+2028 and U+00A0 in mount names, and writes `$HOME` as `~` in report paths and errors.
- Bench reports include `script_sha256` and workload sizes. If a timed CPU, memory, disk or HTTPS step raises or omits required metrics, the run exits 1, discards that step’s partial metrics and prints the JSON report with the step named in `errors`. All metrics, including curl’s four HTTPS numbers, must be finite, positive and nonzero at six decimals. Invalid values never appear as `Infinity` or `0.000000`.
- Geekbench treats exit 0 without Single-/Multi-Core scores as an error. Results include the binary’s SHA-256 because cached installs are trusted after the initial tarball verification.
- The `bench` profile fetches its pinned asset over HTTPS only, for the URL and every redirect (`--proto`, `--proto-redir`), so a redirect cannot land the measured body on plaintext.
- A launch that cannot enter its workdir releases the `running` claim, so a retry runs the profile instead of silently doing nothing.
- A non-UTF-8 branch is refused at launch instead of failing the session save.
- Provider `provision` on a session that already records handle and address is a no-op, so a replay after an ambiguous failure cannot ask the plugin for a second machine; a plugin that breaks the stdout contract reports the protocol error beside its exit status.
- `agy` release names the tmux session and the log path it failed on.
- `doctor` reports a missing home directory instead of stat'ing backend files under a temp dir.
- The Grok environment's whitespace nonce renders its counter and random halves in fixed-width binary, so no field's leading zeros shift bits into the next one and two different runs can never spell the same mark, which Grok would drop as an unchanged write.
- `grok-keepalive.sh` accepts the legacy `MMDD-HHMMSS` session ID stored sessions still carry and names a `SORTIE_KEEPALIVE_BIN` missing from `PATH` before the loop; the headscale-forward, tailscale-CNI and pod-route helpers name a missing tool and exit before any side effect.
- `rm`'s work check sizes its `git cat-file` capture from the widest reply (`<64-hex id> missing`, not 64 bytes a query), so a full 4096-commit batch of objects this checkout lacks no longer overflows it and reports local commits as machine-only work.
- The `bench` report names the CPU window it could not take: a run with no `/proc/stat` reading on both sides of its timed steps, or counters that went backwards across them, says so instead of leaving `cpu_window_s` out where a reader cannot tell it from a report written before the field existed.
- `textbound.RedactHome` matches `$HOME` as given beside its cleaned spelling and renders one separator, so a padded `$HOME`, or one holding `//`, no longer leaves the username-bearing path unredacted in a shareable snippet nor renders it as `~//proj`.
- `ls` takes a provider session's machine state from its provider instead of an SSH dial, so a machine the provider stopped no longer reads `running` while it still answers SSH, and a stopped row no longer waits on a handshake.

## 0.14.0

### Added

- External provider backend (`--backend=provider`, `--provider=NAME` or `$SORTIE_PROVIDER`, repeatable `--provider-opt=KEY=VALUE`): delegates machine lifecycle (`provision`, `status`, `release`) over stdio JSON to a `sortie-provider-<NAME>` executable on `PATH` and connects over direct TCP SSH without `ntfy` or `tailcat`. Provider names are restricted to lowercase ASCII letters, digits and hyphens so session files cannot name arbitrary paths or flags; early `{"handle":...}` lines persist immediately for rollback on interrupt.
- Per-session pinned SSH host key (`host_key` on session records and `vm.Conn`): external providers can return an ephemeral machine's SSH host public key (`"<type> <base64>"`) for cryptographic verification on every dial without modifying `~/.ssh/known_hosts`.

### Fixed

- `rm --force` removes an `--image` session whose machine cannot reach Docker; plain `rm` refuses it with nothing removed, where both used to fail.
- `rm` signals the PID in `profile.pid` only while that process is still the profile, so after a reboot or a crashed launcher it cannot stop an unrelated process.
- `rm` and `prune` without a GitHub token name the deploy key (`"sortie ID"` on the repo) a launch interrupted before recording its ID may have left, instead of skipping the search silently.

## 0.13.0

First release under the sortie name. Releases through 0.12.0 used the previous name; `git show v0.12.0:CHANGELOG.md` has their notes.

### Breaking

- Renamed to Sortie: module `github.com/maci0/sortie`, binary and release assets `sortie_X.Y.Z_<os>_<arch>`, env vars `SORTIE_BACKEND` and `SORTIE_SSH_KEY`, local state under `sortie` (`XDG_STATE_HOME` or `~/.local/state`), remote work under `~/.sortie`, ntfy topics `sortie-<hex>`. The legacy updater cannot install Sortie: install sortie with `go install` or a release download, and finish or `rm` existing sessions with the old binary first, since Sortie uses a separate session store.
- Launching needs the `up` command; a bare `sortie` prints help. Flags use plain names (`--backend`, `--host`, `--message`, `--detach`, `--keep`), only arguments after `--` reach the profile, and an unknown flag or a bare argument before `--` is a usage error. The `upgrade` alias is gone; use `update`.
- Use `--profile=shell` to start a VM without running a workload. The remote log is `run.log` for every profile.
- `update --check` exits 3, not 1, when a newer release exists, so a script can tell it from a failed check. A failed `doctor` check also prints `sortie: a doctor check failed` on stderr.

### Added

- `-o json` (before the command) prints one JSON document from `up --detach`, `status`, `wait`, `pull`, `ls`, `rm`, `doctor`, `update` and `version`, and reports failures as a JSON error envelope on stderr. `sortie schema [COMMAND]` prints the [clispec](https://clispec.dev) 0.3 capability document.
- Launch profiles: `--profile` selects gauntlet (default), shell, k0s, nomad, bench, or geekbench; `--profile-file` runs your own script; `--env-file` uploads `NAME=VALUE` lines to the profile; `--image` runs the profile inside `docker run --privileged --network host`.
- A Grok launch that fails before its address arrives quotes the agent's last chat message in the error (one line, controls stripped, 300 bytes at most), so a refusal or a failed step shows without opening Grok.
- `doctor --backend=grok` warns about each live Grok agent sortie launched that no session tracks (running, finished, failed or paused, not archived), such as one whose session file was lost; `rm --force AGENT` archives one by its `bc-...` ID. The account's other Grok agents and rvm-gauntlet's are not listed.
- `prune` forgets archived or cancelled Grok sessions and deletes their deploy keys, keeping saved logs; it never contacts the machine.

### Changed

- Clarify self-update messages on Windows and when the running build is ahead of the latest release.
- `rm` refuses to release a cloud machine it cannot reach, or one with no recorded address, since it cannot check the run or the checkout for unpushed work; `rm --force` releases it anyway.
- `pull` drops `refs/remotes/sortie-<id>/*` refs for branches deleted on the machine.
- `doctor --profile=NAME` checks what `up` needs for that profile; the git, microagent, token and identity checks apply to gauntlet, and a missing repository is a failed check (was a warning).
- A `build.zig.zon` with a malformed `minimum_zig_version` fails setup instead of skipping the Zig install.
- `sortie-git-safe.sh` pins drivers from worktree-scoped config too, has no 64-pin limit, finds the subcommand after `--git-dir`, `-c` and similar options, and adds `--no-ext-diff` to `diff`, `log` and `show`.

### Fixed

- agy: `up` named the tmux session `=NAME`, so later commands could not find it.
- `rm` of a script profile stops the profile and its `--image` container before wiping the workdir.
- Grok: a non-sole launch strips a boot terminal an earlier session left in the environment, and `rm` archives a paused agent.
- A session file removed by a concurrent `rm` made `ls` warn of corruption and `rm --all` refuse.
- `ls` re-reads a session before recording its tool versions, so it no longer writes back a session a concurrent command changed or removed.
- Two `update` runs on one install directory take turns (Linux, macOS), so neither replaces the binary or its `.prev` rollback copy under the other.
- `--profile-file` and `--env-file` paths keep Unicode spaces and format characters at their ends; only ASCII whitespace is trimmed.
- Trust lock files are named `<id>.resume.lock` and `grok-env-<hash>.lock`, not `*.lock.lock`.
- A Resume, boot-terminal deploy or Grok environment restore holding a trust lock times out after 15s, before another process could treat the lock as stale (30s) and break it.
