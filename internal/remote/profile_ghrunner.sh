#!/usr/bin/env bash
# ghrunner profile: runs one GitHub Actions self-hosted runner in a rootless Podman
# container (crun) owned by the unprivileged sortie-runner user, so job code reaches neither the
# login user's files (~/.sortie, keys, env files) nor sudo. Run as ~/.sortie/<id>/profile
# [ARGS...]; ARGS go to the runner's config.sh. Runs as the login user with passwordless `sudo -n`,
# or as root. Safe to re-run.
#
# Env (the session's env file):
#   GH_RUNNER_URL        required  https://github.com/OWNER/REPO, or https://github.com/ORG
#   GH_RUNNER_TOKEN      required  registration token (valid 1 hour), e.g.
#                                  `gh api -X POST repos/OWNER/REPO/actions/runners/registration-token`.
#                                  Piped to the container's stdin, never on this machine's argv.
#   GH_RUNNER_LABELS     optional  extra labels, comma list; `sortie` is always added
#   GH_RUNNER_EPHEMERAL  optional  1 (default): one job, then the runner deregisters and exits;
#                                  0: jobs until stopped, each from a cleaned home
#
# A stop (rm's TERM, tmux's HUP) stops the container; the runner stays registered offline (an
# ephemeral one only if it took no job) until deleted on GitHub.
# Jobs get root inside the container (sudo works) but no Docker, and no cgroup limits on machines
# without systemd. The container network is slirp4netns: outbound only, no host loopback.
set -euo pipefail

# Inputs first: a missing or malformed value exits 2 before any side effect. No value is logged.
for k in GH_RUNNER_URL GH_RUNNER_TOKEN; do
  if [ -z "${!k:-}" ]; then
    echo "ghrunner profile: set $k in the env file" >&2
    exit 2
  fi
done
if ! [[ $GH_RUNNER_URL =~ ^https://github\.com/[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)?$ ]]; then
  echo "ghrunner profile: GH_RUNNER_URL must be https://github.com/OWNER[/REPO]" >&2
  exit 2
fi
if ! [[ $GH_RUNNER_TOKEN =~ ^[A-Za-z0-9_]+$ ]]; then
  echo "ghrunner profile: GH_RUNNER_TOKEN has a character outside [A-Za-z0-9_]" >&2
  exit 2
fi
case ${GH_RUNNER_EPHEMERAL:-1} in
  0) ephemeral=() ;;
  1) ephemeral=(--ephemeral) ;;
  *) echo "ghrunner profile: GH_RUNNER_EPHEMERAL must be 0 or 1" >&2; exit 2 ;;
esac
if [ -n "${GH_RUNNER_LABELS:-}" ] && ! [[ $GH_RUNNER_LABELS =~ ^[A-Za-z0-9_.,-]+$ ]]; then
  echo "ghrunner profile: GH_RUNNER_LABELS has a character outside [A-Za-z0-9_.,-]" >&2
  exit 2
fi

# ghcr.io/actions/actions-runner:2.339.0, index digest from the registry (2026-12-12).
RUNNER_IMAGE=ghcr.io/actions/actions-runner:2.339.0@sha256:10b27a808cadac719f97ba54e0aad3f97de2809fae33a9d7c0e7173147952359
# Tools GitHub's ubuntu-24.04 image has and this image lacks, installed in the container before
# registering: enough for make, cgo/-race, python venvs, pipx, shellcheck, yamllint and rustup jobs. No Docker.
RUNNER_PACKAGES="build-essential make pkg-config jq zip unzip xz-utils file python3 python3-venv python3-pip pipx shellcheck yamllint rustup"
# Node from nodejs.org, as Ubuntu's 18 cannot run .mts files. SHA-256 from
# https://nodejs.org/dist/v26.15.0/SHASUMS256.txt (its signature not checked).
NODE_URL=https://nodejs.org/dist/v26.15.0/node-v26.15.0-linux-x64.tar.xz
NODE_SHA256=8cca2e7a67e8e7d21ba7929638b18c5ad1c77a3229c1105b687dd1522b7c3fc6
# The image's PATH plus ~/.local/bin (pipx, pip --user) and ~/.cargo/bin (rustup), as on a hosted
# runner.
JOB_PATH=/home/runner/.local/bin:/home/runner/.cargo/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
RUNNER_USER=sortie-runner
STOP_TIMEOUT=30
D=$PWD
if [[ ${BASH_SOURCE[0]} == */profile ]]; then D=${BASH_SOURCE[0]%/*}; fi # --workdir changes the cwd

host_platform=$(uname -sm)
case "$host_platform" in
  "Linux x86_64") ;;
  *) echo "ghrunner profile: this machine is $host_platform; only Linux x86_64 is supported" >&2; exit 1 ;;
esac
uid=$(id -u)
if [ "$uid" -ne 0 ] && ! sudo -n true 2>/dev/null; then
  echo "ghrunner profile: needs root or passwordless sudo (sudo -n)" >&2
  exit 1
fi
root=()
if [ "$uid" -ne 0 ]; then root=(sudo -n); fi
as_root() { "${root[@]}" "$@"; }
# apt waits only for dpkg's lock, and only if told to. A machine that is updating itself holds the others too.
apt_get() {
  local end=$((SECONDS + 300)) log rc
  log=$(mktemp)
  while :; do
    rc=0
    # A file, not a pipe: a service the packages start could hold a pipe open.
    as_root env DEBIAN_FRONTEND=noninteractive LC_ALL=C apt-get -o DPkg::Lock::Timeout=60 "$@" </dev/null 2>"$log" || rc=$?
    if [ "$rc" -eq 0 ] || [ "$SECONDS" -ge "$end" ] || [[ $(<"$log") != *"Could not get lock"* ]]; then break; fi
    echo "waiting for another apt to finish" >&2
    sleep 5
  done
  [ ! -s "$log" ] || printf '%s\n' "$(<"$log")" >&2
  rm -f "$log"
  return "$rc"
}

if ! command -v podman >/dev/null || ! command -v crun >/dev/null; then
  echo "ghrunner profile: installing podman with apt-get"
  # force-confold and no stdin: fuse3's /etc/fuse.conf prompt otherwise fails the install.
  apt_get -qq update
  apt_get -qq -o Dpkg::Options::=--force-confold install -y podman crun uidmap slirp4netns fuse-overlayfs
fi
if ! id "$RUNNER_USER" >/dev/null 2>&1; then
  "${root[@]}" useradd -m -s /usr/sbin/nologin "$RUNNER_USER" 2>/dev/null || id "$RUNNER_USER" >/dev/null
fi
grep -q "^$RUNNER_USER:" /etc/subuid || { echo "ghrunner profile: $RUNNER_USER has no /etc/subuid range" >&2; exit 1; }
ruid=$(id -u "$RUNNER_USER")
rhome=$(getent passwd "$RUNNER_USER" | cut -d: -f6)
# Without systemd no login session creates the runtime dir rootless Podman needs.
"${root[@]}" install -d -o "$RUNNER_USER" -m 700 "/run/user/$ruid"

# A plain command, so $! is sudo, which relays signals to podman. cwd / : the session dir is not
# the runner user's to enter.
as_runner=("${root[@]}" runuser -u "$RUNNER_USER" -- env -C / -i "HOME=$rhome" "XDG_RUNTIME_DIR=/run/user/$ruid" PATH=/usr/sbin:/usr/bin:/sbin:/bin)
name=sortie-${D##*/}
labels=sortie${GH_RUNNER_LABELS:+,$GH_RUNNER_LABELS}

"${as_runner[@]}" podman pull -q "$RUNNER_IMAGE" >>"$D/run.log" 2>&1

# Job-started hook: a job starts with an empty workspace and the runner's home as registration left
# it, as on a hosted runner, except the rest of _work (the setup-* tool cache). A non-ephemeral
# runner otherwise hands one job's ~/go, ~/.cache or read-only build output to the next. Entries are
# made writable first: Go writes its module cache read-only, and builds can leave such trees.
# shellcheck disable=SC2016 # runs in the container
"${as_runner[@]}" tee "$rhome/job-started.sh" >/dev/null <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
shopt -s dotglob nullglob
remove() { chmod -R u+w -- "$@"; rm -rf -- "$@"; }
cd "$HOME"
for e in *; do
  if [ "$e" = _work ] || grep -qxF -- "$e" .sortie-keep; then continue; fi
  remove "$e"
done
cd "$GITHUB_WORKSPACE"
set -- *
[ "$#" -eq 0 ] || remove "$@"
EOF
"${as_runner[@]}" chmod 755 "$rhome/job-started.sh"

# $packages is split on spaces on purpose. The token arrives on stdin and lives in a shell variable
# until exec, so run.sh and the job it runs inherit neither. config.sh reads it from its environment:
# every user of this machine can see the arguments of processes in the container. .sortie-keep lists
# the home entries after registration, itself included.
# shellcheck disable=SC2016 # expanded by the container's bash
inner='IFS= read -r t; exec </dev/null; url=$1 name=$2 labels=$3 packages=$4 node_url=$5 node_sha=$6; shift 6
sudo apt-get -qq update && sudo DEBIAN_FRONTEND=noninteractive apt-get -qq install -y $packages >/dev/null || exit 1
curl -fsSL --proto =https --tlsv1.2 --connect-timeout 30 --speed-limit 1024 --speed-time 60 -o /tmp/node.tar.xz "$node_url" && echo "$node_sha  /tmp/node.tar.xz" | sha256sum -c - >/dev/null && sudo tar -xJf /tmp/node.tar.xz -C /usr/local --strip-components=1 && rm /tmp/node.tar.xz || exit 1
ACTIONS_RUNNER_INPUT_TOKEN=$t ./config.sh --unattended --disableupdate --replace --url "$url" --name "$name" --labels "$labels" "$@" || exit 1
unset t; ls -A ~ >~/.sortie-keep; exec ./run.sh'

echo "ghrunner profile: starting runner $name"
# A child, not exec: rm closes the log pipe, so output goes to run.log directly and a stop runs
# `podman stop`, which sends the runner SIGINT for a graceful exit.
stopped='' pid=''
stop() { "${as_runner[@]}" podman stop -t "$STOP_TIMEOUT" "$name" >>"$D/run.log" 2>&1 || true; }
trap 'stopped=1; [ -z "$pid" ] || stop' TERM HUP INT
printf '%s\n' "$GH_RUNNER_TOKEN" | "${as_runner[@]}" podman run --rm -i --replace --init --name "$name" \
  --runtime crun --stop-signal SIGINT -v "$rhome/job-started.sh:/opt/sortie/job-started.sh:ro" \
  -e ACTIONS_RUNNER_HOOK_JOB_STARTED=/opt/sortie/job-started.sh \
  -e PATH="$JOB_PATH" "$RUNNER_IMAGE" bash -c "$inner" _ "$GH_RUNNER_URL" "$name" "$labels" "$RUNNER_PACKAGES" "$NODE_URL" "$NODE_SHA256" "${ephemeral[@]}" "$@" \
  >>"$D/run.log" 2>&1 &
pid=$!
unset GH_RUNNER_TOKEN
# A stop between the fork and the line above found no pid to act on.
[ -z "$stopped" ] || stop
rc=0
wait "$pid" || rc=$?
# A trapped signal returns wait early; wait again for podman itself.
while kill -0 "$pid" 2>/dev/null; do
  rc=0
  wait "$pid" || rc=$?
done
if [ -n "$stopped" ]; then exit 0; fi
exit "$rc"
