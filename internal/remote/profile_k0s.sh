#!/usr/bin/env bash
# k0s worker profile: joins this machine to an existing k0s controller as a worker, runs
# `k0s worker` until stopped, then `k0s reset`. Run as ~/.sortie/<id>/profile [ARGS...]; ARGS (what
# the user put after the profile name) go to `k0s worker` unchanged. Safe to re-run.
#
# Env (exported from the session's env file):
#   K0S_TOKEN    required  worker join token (`k0s token create --role=worker` on the controller).
#                          Written mode 600 to k0s-token beside this script and passed with --token-file, never argv.
#   NODE_IP      optional  kubelet --node-ip (comma-separated for dual stack)
#   NODE_NAME    optional  kubelet --hostname-override (lowercase DNS name)
#   NODE_LABELS  optional  k0s worker --labels, key=value,...
#   NODE_TAINTS  optional  k0s worker --taints, key=value:effect,...
#
# The controller must be reachable from this machine; the worker uses whatever CNI the cluster
# ships. Observed on Grok VMs (2026-12-09): kube-router, the default k0s CNI, failed because the
# VM kernel lacks ipset support, and two Grok VMs had no direct UDP path to each other.
# Data and kubelet root dirs are separate from a default k0s install on the same host.
set -euo pipefail

# Inputs first: a missing or malformed value exits 2 before any side effect. Builtins only.
if [ -z "${K0S_TOKEN:-}" ]; then
  echo "k0s profile: set K0S_TOKEN in the env file" >&2
  exit 2
fi
# NODE_IP and NODE_NAME are joined into the single --kubelet-extra-args string, which k0s
# splits on spaces: anything but address or DNS-name characters would add kubelet flags.
if [ -n "${NODE_IP:-}" ] && ! [[ $NODE_IP =~ ^[0-9A-Fa-f.:,]+$ ]]; then
  echo "k0s profile: NODE_IP must be an IP address (comma-separated for dual stack)" >&2
  exit 2
fi
if [ -n "${NODE_NAME:-}" ] && ! [[ $NODE_NAME =~ ^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$ ]]; then
  echo "k0s profile: NODE_NAME must be a lowercase DNS name" >&2
  exit 2
fi

K0S_VERSION=v1.37.3+k0s.0
# SHA-256 of k0s-v1.37.3+k0s.0-amd64 from the release's sha256sums.txt
# (https://github.com/k0sproject/k0s/releases/download/v1.37.3%2Bk0s.0/sha256sums.txt);
# matches GitHub's asset digest.
K0S_SHA256=1104c14987757196b9b7966714aa10bed9a6608cdb5b7f8313d5a9ae709c6840
K0S_URL=https://github.com/k0sproject/k0s/releases/download/v1.37.3%2Bk0s.0/k0s-v1.37.3+k0s.0-amd64
K0S_DATA_DIR=/var/lib/k0s-sortie
K0S_KUBELET_ROOT=/var/lib/kubelet-sortie-k0s
D=$PWD
if [[ ${BASH_SOURCE[0]} == */profile ]]; then D=${BASH_SOURCE[0]%/*}; fi # --workdir changes the cwd

host_platform=$(uname -sm)
case "$host_platform" in
  "Linux x86_64") ;;
  *) echo "k0s profile: this machine is $host_platform; only Linux x86_64 is supported" >&2; exit 1 ;;
esac
for t in curl sha256sum flock; do
  command -v "$t" >/dev/null || { echo "k0s profile: missing on this machine: $t" >&2; exit 1; }
done
uid=$(id -u)
if [ "$uid" -ne 0 ] && ! sudo -n true 2>/dev/null; then
  echo "k0s profile: needs root or passwordless sudo (sudo -n)" >&2
  exit 1
fi

# Shared across sessions: download to a per-process temp dir beside the destination, verify,
# then rename into place. mv -T refuses to nest inside a dir a racing rerun already published.
k0s_dir=$HOME/.sortie/k0s/$K0S_VERSION
if [ ! -x "$k0s_dir/k0s" ]; then
  mkdir -p "$HOME/.sortie/k0s"
  k0s_tmp=$(mktemp -d "$HOME/.sortie/k0s/.install-XXXXXX")
  trap 'rm -rf "$k0s_tmp"' EXIT
  curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 30 --speed-limit 1024 --speed-time 60 -o "$k0s_tmp/k0s" "$K0S_URL"
  echo "$K0S_SHA256  $k0s_tmp/k0s" | sha256sum -c -
  chmod 755 "$k0s_tmp/k0s"
  mv -T "$k0s_tmp" "$k0s_dir" 2>/dev/null || [ -x "$k0s_dir/k0s" ] ||
    { echo "k0s profile: failed to install k0s $K0S_VERSION into $k0s_dir" >&2; exit 1; }
  rm -rf "$k0s_tmp"
  trap - EXIT
fi

# mktemp creates the file mode 600; the rename replaces any older token file whole.
token_tmp=$(mktemp "$D/k0s-token-XXXXXX")
printf '%s\n' "$K0S_TOKEN" >"$token_tmp"
mv -f "$token_tmp" "$D/k0s-token"
unset K0S_TOKEN

lock=/run/lock/sortie-k0s-worker.lock
dirs=("--data-dir=$K0S_DATA_DIR" "--kubelet-root-dir=$K0S_KUBELET_ROOT")
args=("$k0s_dir/k0s" worker "--token-file=$D/k0s-token" "${dirs[@]}")
kubelet_args=()
if [ -n "${NODE_IP:-}" ]; then kubelet_args+=("--node-ip=$NODE_IP"); fi
if [ -n "${NODE_NAME:-}" ]; then kubelet_args+=("--hostname-override=$NODE_NAME"); fi
if [ "${#kubelet_args[@]}" -gt 0 ]; then args+=("--kubelet-extra-args=${kubelet_args[*]}"); fi
if [ -n "${NODE_LABELS:-}" ]; then args+=("--labels=$NODE_LABELS"); fi
if [ -n "${NODE_TAINTS:-}" ]; then args+=("--taints=$NODE_TAINTS"); fi

root=()
if [ "$uid" -ne 0 ]; then root=(sudo -n); fi

# One worker per host. This shell holds the lock and k0s gets no copy (9<&-): k0s's containerd
# would inherit it and, orphaned, keep the host locked after k0s is gone.
[ -e "$lock" ] || "${root[@]}" touch "$lock"
exec 9<"$lock"
flock -n 9 || { echo "k0s profile: another k0s worker holds $lock" >&2; exit 1; }

# A child, not exec: k0s leaves its pod containers running when it exits, so a stop (rm's TERM,
# tmux's HUP) ends with `k0s reset`. k0s writes to run.log directly: rm closes the log pipe, and
# a write to it would kill k0s with SIGPIPE mid-shutdown, orphaning containerd. A plain command,
# not a function, so $! is sudo (or k0s), which relays the signal. The log stays open for the reset: rm
# deletes the session directory while the worker is still shutting down.
exec 8>>"$D/run.log"
stopped='' pid=''
trap 'stopped=1; [ -z "$pid" ] || kill -TERM "$pid" 2>/dev/null || true' TERM HUP INT
"${root[@]}" "${args[@]}" "$@" 9<&- </dev/null >&8 2>&1 8>&- &
pid=$!
# A stop between the fork and the line above found no pid to signal.
[ -z "$stopped" ] || kill -TERM "$pid" 2>/dev/null || true
rc=0
wait "$pid" || rc=$?
# A trapped signal returns wait early; wait again for k0s itself.
while kill -0 "$pid" 2>/dev/null; do
  rc=0
  wait "$pid" || rc=$?
done
if [ -n "$stopped" ]; then
  "${root[@]}" "$k0s_dir/k0s" reset "${dirs[@]}" 9<&- </dev/null >&8 2>&1 8>&- || true
fi
exit "$rc"
