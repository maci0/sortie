#!/usr/bin/env bash
set -euo pipefail

if (($#)); then
  echo "usage: sortie run [OPTIONS] gust" >&2
  exit 2
fi
platform=$(uname -sm)
if [[ $platform != 'Linux x86_64' ]]; then
  echo "gust profile: requires a Linux x86-64 worker" >&2
  exit 1
fi

swap_gib=${GUST_SWAP_GIB:-8}
if [[ ! $swap_gib =~ ^(0|[1-9][0-9]{0,3})$ ]]; then
  echo "gust profile: GUST_SWAP_GIB must be an integer from 0 through 9999" >&2
  exit 2
fi

root=()
uid=$(id -u)
if ((uid != 0)); then
  root=(sudo -n)
fi
apt_get() {
  local end=$((SECONDS + 300)) log rc
  log=$(mktemp)
  while :; do
    rc=0
    # A file, not a pipe: a service the packages start could hold a pipe open.
    "${root[@]}" env DEBIAN_FRONTEND=noninteractive LC_ALL=C apt-get -o DPkg::Lock::Timeout=60 "$@" </dev/null 2>"$log" || rc=$?
    if [ "$rc" -eq 0 ] || [ "$SECONDS" -ge "$end" ] || [[ $(<"$log") != *"Could not get lock"* ]]; then break; fi
    echo "waiting for another apt to finish" >&2
    sleep 5
  done
  [ ! -s "$log" ] || printf '%s\n' "$(<"$log")" >&2
  rm -f "$log"
  return "$rc"
}
PATH=$PATH:/usr/sbin:/sbin
packages=()
command -v bwrap >/dev/null || packages+=(bubblewrap)
command -v curl >/dev/null || packages+=(curl)
command -v tar >/dev/null || packages+=(tar)
command -v xz >/dev/null || packages+=(xz-utils)
if [[ ! -s ${SSL_CERT_FILE:-/etc/ssl/certs/ca-certificates.crt} && ! -s /etc/pki/tls/certs/ca-bundle.crt ]]; then
  packages+=(ca-certificates)
fi
if ((${#packages[@]})); then
  if ! command -v apt-get >/dev/null; then
    echo "gust profile: install these missing packages before launching: ${packages[*]}" >&2
    exit 1
  fi
  apt_get update -qq
  apt_get install -y --no-install-recommends "${packages[@]}"
fi

unprivileged=()
if ((uid == 0)); then
  unprivileged=(setpriv --reuid nobody --regid "$(id -g nobody)" --clear-groups --inh-caps=-all)
fi
if ! "${unprivileged[@]}" bwrap --unshare-user --unshare-net --ro-bind / / -- /bin/true; then
  echo "gust profile: unprivileged Bubblewrap could not start a process in a network namespace" >&2
  echo "Check the host's user namespace policy, including AppArmor restrictions and container seccomp rules." >&2
  exit 1
fi
echo "gust profile: Bubblewrap network sandbox ready"

if ((swap_gib > 0)); then
  # Read again under the lock in case another session added swap while this one waited.
  if ! awk 'NR == 2 { exit 1 }' /proc/swaps; then
    echo "gust profile: reusing active swap"
  elif ! "${root[@]}" flock /run/sortie-gust-swap.lock bash -s -- "$swap_gib" <<'SWAP'
set -euo pipefail
if ! awk 'NR == 2 { exit 1 }' /proc/swaps; then
  echo "gust profile: reusing active swap"
  exit 0
fi
gib=$1
free_kib=$(df -Pk /var/lib | awk 'NR == 2 { print $4 }')
if [[ ! $free_kib =~ ^[0-9]+$ ]] || ((free_kib < (gib + 1) * 1024 * 1024)); then
  echo "gust profile: warning: skipping swap (requires the requested size plus 1 GiB free on /var/lib)" >&2
  exit 0
fi
dir=/var/lib/sortie-gust
install -d -m 0700 "$dir"
swap=$(mktemp "$dir/swap.XXXXXXXX")
trap 'rm -f "$swap"' EXIT
dd if=/dev/zero of="$swap" bs=1M count="$((gib * 1024))" status=none
mkswap "$swap" >/dev/null
swapon "$swap"
trap - EXIT
printf 'gust profile: enabled %s GiB swap\n' "$gib"
SWAP
  then
    echo "gust profile: warning: could not enable swap" >&2
  fi
fi

cpus=$(nproc)
mem=$(awk '/^MemTotal:/ { printf "%.0f", $2 / 1024 }' /proc/meminfo)
disk=$(df -Pk "$HOME" | awk 'NR == 2 { printf "%.1f", $4 / 1048576 }')
printf 'gust profile: %s CPUs, %s MiB memory, %s GiB free disk in home filesystem\n' "$cpus" "$mem" "$disk"

name=
if [[ -r ${BASH_SOURCE[0]%/*}/gust-name ]]; then
  name=$(<"${BASH_SOURCE[0]%/*}/gust-name")
fi
if [[ $name =~ ^gust-[a-zA-Z0-9][a-zA-Z0-9_.-]{0,57}$ ]]; then
  printf 'gust workers set %s\n' "$name"
else
  echo "gust profile: Gust will not accept this session name (use a name like gust-1)" >&2
fi
