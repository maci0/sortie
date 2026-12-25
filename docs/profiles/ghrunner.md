# GitHub Actions runner

![The launcher uploads gh.env over SSH to the login user’s session directory. The token reaches the rootless Podman runner on stdin. The container registers and polls GitHub Actions over outbound connections and cannot access the login user’s session directory.](../assets/diagrams/profiles-ghrunner.svg)

Runs one ephemeral self-hosted runner from digest-pinned `ghcr.io/actions/actions-runner` in rootless Podman (`crun`) owned by unprivileged `sortie-runner`. Jobs have in-container root (`sudo` works) but cannot access the login user's home, `~/.sortie`, host sudo, or Docker; `slirp4netns` provides outbound-only networking with no host loopback.

Pre-registration installs `build-essential`, `make`, `pkg-config`, `jq`, `zip`, `unzip`, `xz-utils`, `file`, `python3` (+ `venv`/`pip`), `pipx`, `shellcheck`, `yamllint`, and `rustup` via apt, plus pinned SHA-256-checked Node 26 from nodejs.org (typical `ubuntu-24.04` jobs work; Docker jobs fail). Jobs get `~/.local/bin` on `PATH`; a job-started hook resets the runner home, emptying the workspace and deleting everything except the rest of `_work` (the `setup-*` tool cache).

Needs Linux x86_64 with root or passwordless sudo. Installs `podman`, `crun`, `uidmap`, `slirp4netns`, and `fuse-overlayfs` via `apt-get` if missing, creates `sortie-runner`, and creates `/run/user/UID` directly (Grok VMs lack systemd, so no cgroup limits apply and a job can use the full host).

Create a registration token (valid one hour) and start the runner:

```sh
umask 077
printf 'GH_RUNNER_URL=https://github.com/OWNER/REPO\nGH_RUNNER_TOKEN=%s\n' \
  "$(gh api -X POST repos/OWNER/REPO/actions/runners/registration-token --jq .token)" > gh.env
sortie run -d --env-file=gh.env ghrunner
```

For an organization, use `https://github.com/ORG` and `orgs/ORG/actions/runners/registration-token`. `GH_RUNNER_LABELS` adds labels to `self-hosted,Linux,X64,sortie`. Arguments after `ghrunner` go to the runner's `config.sh` (e.g. `--runnergroup NAME`). The token reaches the container on stdin, never an argv, and no process the job can see holds it.

## Check registration and cleanup

Check `sortie logs --follow=false --tail 40 ID` for registration (detached launches return before registration finishes — confirm online in GitHub before dispatching). Each launch needs a fresh token (restarts reuse the uploaded env, including expired tokens).

By default, `sortie-ID` runs one job, deregisters, and exits; `GH_RUNNER_EPHEMERAL=0` runs until `sortie rm` (cleaned between jobs by the hook above). `sortie rm` stops gracefully; still-registered runners (non-ephemeral, or ephemeral taking no job) stay listed offline on GitHub until deleted:

```sh
gh api -X DELETE repos/OWNER/REPO/actions/runners/$(gh api repos/OWNER/REPO/actions/runners --jq '.runners[]|select(.name=="sortie-ID").id')
```

Do not attach a runner to a public repository: a pull request from a fork can run its workflow on it.

Benchmark behind the runtime choice (Grok VM, 4 vCPU, seconds): a cold `go build ./cmd/...` of sortie took 45 with crun, 49 with plain `unshare` + chroot and 61 to 65 with gVisor, whose fork/exec was about 6 times slower.
