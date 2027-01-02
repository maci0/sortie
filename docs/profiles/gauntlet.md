# Gauntlet review

![Prepare a remote checkout over SSH, run Gauntlet in tmux, then fetch changes with sortie pull.](../assets/diagrams/profiles-gauntlet.svg)

Clean, pushed GitHub branch:

```sh
sortie doctor --profile=gauntlet
sortie run --keep -d --name review gauntlet review -r project
```

Checks out branch, copies host `user.name`/`user.email`, uploads the default Microagent config, deploy key, env (`--env-file`, `-e NAME`) via SSH. Cloud VMs: `run.sh` installs pinned toolchains (`internal/remote/toolchains.sh`): `.sortie/install.sh` if present, else Go/uv/Node/bun/rustup/shellcheck per repo (Grok runs same as env `install` for Builds snapshots; cloud agent installs nothing). Runs in tmux w/ trailing args + env (e.g. `OTEL_EXPORTER_OTLP_ENDPOINT`); GitHub token stays on host for API. [Install](../../README.md#install)

Pins: Go (`go.work`/`go.mod`, newest if lang-version-only); Node (`.nvmrc`/`.node-version`: exact/range `22`/`^1.2.3`/`latest`/`lts/*`/`lts/jod`); bun (`.bun-version`: exact/range/`latest`/`canary`; matching Node/bun kept); uv (newest matching `required-version` in `uv.toml`/`pyproject.toml`). All hosts: `minimum_zig_version` (`build.zig.zon`) installs lowest Zig in minor line (`0.14.1`→`0.14.1`, `0.15.0`→`0.15.1`, or current dev if unreleased) ahead of system Zig on `PATH`; raise min for newer.

`sortie logs ID`, `sortie wait ID`. `--keep` retains cloud VMs for `sortie pull ID` (commits + uncommitted).

## Review with Antigravity

Use a trusted Linux x86-64 worker and a Gauntlet release whose `review --help` advertises a fail-closed `--quota-stop-pct` guard. Select the coding agent independently of the VM backend.

```sh
sortie run --gauntlet-agent=agy --keep -d --name audit gauntlet review -r project
```

Or save this [Sortiefile](../fleet/README.md#use-a-custom-sortiefile) and run `sortie compose --file Sortiefile up -d`.

```yaml
services:
  audit:
    profile: gauntlet
    gauntlet_agent: agy
    args: [review, -r, project]
```

1. Launch one worker from a terminal in text mode, even with `-d`. Omit `-e`, `--env-file`, and `versions.microagent`. Use `versions.gauntlet` to pin a compatible release. The default `microagent` path and its configuration are unchanged.
2. Sortie checks Gauntlet support and installs the [official CLI](https://antigravity.google/cli/install.sh) into the session's `bin` directory. It skips Microagent downloads and config, and uses the worker's own Antigravity login. The normal repository deploy key flow still applies.
3. If signed out, follow `agy login --no-browser` on the direct SSH terminal. Open the displayed URL yourself and enter the code only there. Keep the terminal private. Sortie neither records this exchange in the review log nor copies local login data. Cancellation or failed status verification aborts before Gauntlet starts.
4. Sortie runs `gauntlet review --agents agy:gemini-4-neon --once --quota-stop-pct 85` plus your review options. Omit duplicate agent, loop and quota flags. At 85% used in any applicable window, Gauntlet finishes in-flight work, stops dispatching reviews and retries, and preserves the journal and results. The guard checks Gemini and global limits, ignoring unrelated Claude/GPT pools. Missing, ambiguous or unauthenticated usage stops dispatch even with `--once`. The signed-in account must offer Gemini Neon.
5. Collect results before removing the worker. Sign out with `sortie exec audit -- '~/.sortie/ID/bin/agy logout'` on a retained host (replace `ID` with the session ID).

## Collect a review

```sh
sortie logs --tail 30 --follow=false review
sortie wait review
sortie pull review
sortie rm --dry-run review
```

Inspect branches + opt `wip` under `refs/remotes/sortie-ID/` (numeric ID) pre-`rm`. Fresh run/review. Rejects `--image`, `--workdir`. [Telemetry](../fleet/README.md#telemetry)
