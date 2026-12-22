# GitHub Actions runner

![The launcher uploads gh.env over SSH to the login user’s session directory. The token reaches the rootless Podman runner on stdin. The container registers and polls GitHub Actions over outbound connections and cannot access the login user’s session directory.](../assets/diagrams/profiles-ghrunner.svg)

Runs one ephemeral self-hosted runner from the official `ghcr.io/actions/actions-runner` image, pinned by digest, in a rootless Podman container (crun) owned by the unprivileged `sortie-runner` user. Job code gets root inside the container (so `sudo` works) but cannot reach the login user's home, `~/.sortie`, host sudo, or Docker. The container network is slirp4netns: outbound only, no host loopback.

The container installs `build-essential`, `make`, `pkg-config`, `jq`, `zip`, `unzip`, `xz-utils`, `file`, `python3` with `venv` and `pip`, `pipx`, `shellcheck`, `yamllint` and `rustup` with apt, and a pinned, SHA-256-checked Node 26 from nodejs.org, before it registers, so typical `ubuntu-24.04` jobs run; jobs that need Docker fail. Jobs get `~/.local/bin` on `PATH`, and each starts with the runner's home as registration left it: a job-started hook empties the workspace and deletes everything else except the rest of `_work` (the setup-* tool cache).

Needs Linux x86_64 with root or passwordless sudo. The profile installs `podman`, `crun`, `uidmap`, `slirp4netns` and `fuse-overlayfs` with apt-get when missing, creates `sortie-runner`, and creates its `/run/user/UID` itself, since Grok VMs run without systemd. Without systemd there are no cgroup limits, so a job can use the whole machine.

Create a registration token (valid one hour) and start the runner:

```sh
umask 077
printf 'GH_RUNNER_URL=https://github.com/OWNER/REPO\nGH_RUNNER_TOKEN=%s\n' \
  "$(gh api -X POST repos/OWNER/REPO/actions/runners/registration-token --jq .token)" > gh.env
sortie run -d --env-file=gh.env ghrunner
```

For an organization, use `https://github.com/ORG` and `orgs/ORG/actions/runners/registration-token`. `GH_RUNNER_LABELS` adds labels to `self-hosted,Linux,X64,sortie`. Arguments after `ghrunner` go to the runner's `config.sh` (e.g. `--runnergroup NAME`). The token reaches the container on stdin, never an argv, and no process the job can see holds it.

## Check registration and cleanup

Use `sortie logs --follow=false --tail 40 ID` for registration progress. A detached launch can succeed before registration finishes, so confirm the runner is online in the repository or organization before dispatching a matching workflow. Each new launch needs a fresh registration token; a restart reuses the uploaded environment, including an expired token.

By default, runner `sortie-ID` takes one job, deregisters and exits; with `GH_RUNNER_EPHEMERAL=0` it takes jobs until `sortie rm` (the job-started hook above cleans up between jobs). `sortie rm` stops it gracefully; a runner that is still registered (any non-ephemeral one, or an ephemeral one that took no job) stays listed offline on GitHub until you delete it there:

```sh
gh api -X DELETE repos/OWNER/REPO/actions/runners/$(gh api repos/OWNER/REPO/actions/runners --jq '.runners[]|select(.name=="sortie-ID").id')
```

Do not attach a runner to a public repository: a pull request from a fork can run its workflow on it.

Benchmark behind the runtime choice (Grok VM, 4 vCPU, seconds): a cold `go build ./cmd/...` of sortie took 45 with crun, 49 with plain `unshare` + chroot and 61 to 65 with gVisor, whose fork/exec was about 6 times slower.
