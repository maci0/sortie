# GitHub Actions runner

![Launcher uploads gh.env over SSH to the login user's session dir; token passes to the rootless Podman runner on stdin. Container registers and polls GitHub Actions outbound without access to the session dir.](../assets/diagrams/profiles-ghrunner.svg)

Ephemeral runner: digest-pinned `ghcr.io/actions/actions-runner` in rootless Podman (`crun`) as unprivileged `sortie-runner`. In-container root (`sudo`), no login home/`~/.sortie`/host sudo/Docker; `slirp4netns` = outbound-only, no host loopback.

Pre-reg apt: `build-essential`, `make`, `pkg-config`, `jq`, `zip`, `unzip`, `xz-utils`, `file`, `python3` (`venv`/`pip`), `pipx`, `shellcheck`, `yamllint`, `rustup` + SHA-256-pinned Node 26 from nodejs.org (`ubuntu-24.04` jobs work; Docker jobs fail). `~/.local/bin` on `PATH`; job-started hook resets runner home (empties workspace, deletes all except rest of `_work` `setup-*` cache).

Req: Linux x86_64, root/passwordless sudo. Installs `podman`, `crun`, `uidmap`, `slirp4netns`, `fuse-overlayfs` via `apt-get` if missing; creates `sortie-runner`, `/run/user/UID` (Grok lacks systemd → no cgroup limits, full host usable).

Reg token (1h TTL):

```sh
umask 077
printf 'GH_RUNNER_URL=https://github.com/OWNER/REPO\nGH_RUNNER_TOKEN=%s\n' \
  "$(gh api -X POST repos/OWNER/REPO/actions/runners/registration-token --jq .token)" > gh.env
sortie run -d --env-file=gh.env ghrunner
```

Org: `https://github.com/ORG`, `orgs/ORG/actions/runners/registration-token`. `GH_RUNNER_LABELS` appends to `self-hosted,Linux,X64,sortie`. Trailing args → `config.sh` (e.g. `--runnergroup NAME`). Token via stdin (never argv; invisible to jobs).

## Check registration and cleanup

`sortie logs --follow=false --tail 40 ID` (detached launches return before registration finishes; confirm online in GitHub before dispatch). Fresh token/launch (restarts reuse uploaded env, incl. expired tokens).

Default `sortie-ID`: 1 job, deregisters, exits; `GH_RUNNER_EPHEMERAL=0`: runs until `sortie rm` (hook cleans between jobs). `sortie rm` stops gracefully; still-registered runners (non-ephemeral/unused) stay offline until deleted:

```sh
gh api -X DELETE repos/OWNER/REPO/actions/runners/$(gh api repos/OWNER/REPO/actions/runners --jq '.runners[]|select(.name=="sortie-ID").id')
```

Never attach to public repos (fork PRs run workflows).

Benchmark (Grok 4 vCPU, cold `go build ./cmd/...`): `crun` 45s, `unshare`+chroot 49s, gVisor 61–65s (~6× slower fork/exec).
