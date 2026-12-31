#!/usr/bin/env bash
# Connect Sortie machines through a running relay profile (docs/profiles/relay.md):
#   scripts/relay-join.sh RELAY WORKER...
# RELAY and WORKER are session names or IDs. Each worker makes its own WireGuard key under /run and
# only the public half leaves it. Safe to repeat: a worker keeps its address, and one that rebooted
# or was replaced under the same name gets it back.
set -euo pipefail
shopt -s inherit_errexit

if (($# < 2)) || [[ $1 == -* ]]; then
  echo 'usage: relay-join.sh RELAY WORKER...' >&2
  exit 2
fi
relay=$1
shift
seen=' '
for name in "$relay" "$@"; do
  # The names reach a remote shell and the relay's peer list.
  if [[ ! $name =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$ ]]; then echo 'bad session name' >&2; exit 2; fi
  if [[ $seen == *" $name "* ]]; then echo "$name is given twice" >&2; exit 2; fi
  seen+="$name "
done
sortie=${SORTIE_BIN:-sortie}
command -v "$sortie" >/dev/null || { echo "sortie binary not found: $sortie" >&2; exit 1; }

self=$(readlink -f "${BASH_SOURCE[0]}")
hub_script=$(<"${self%/*}/../internal/remote/relay_hub.sh")
worker_script=$(<"${self%/*}/../internal/remote/relay_worker.sh")

# field TAG prints the words after TAG from the line of stdin that starts with it.
field() { sed -n "s/^$1 //p" | tail -n 1; }

join() {
  local worker=$1 key peer
  key=$("$sortie" exec "$worker" -- bash -s -- key <<<"$worker_script")
  key=$(field relay-key <<<"$key")
  [[ $key =~ ^[A-Za-z0-9+/]{43}=$ ]] || { echo 'got no public key' >&2; return 1; }
  peer=$("$sortie" exec "$relay" -- bash -s -- "$worker" "$key" <<<"$hub_script")
  peer=$(field relay-peer <<<"$peer")
  [[ $peer =~ ^[0-9.]+\ [0-9.]+/24\ [A-Za-z0-9+/]{43}=\ [0-9.]+:[0-9]+\ [0-9]+$ ]] || { echo 'got no address from the relay' >&2; return 1; }
  # shellcheck disable=SC2086 # five words, matched above
  "$sortie" exec "$worker" -- bash -s -- join $peer <<<"$worker_script"
  echo "${peer%% *}"
}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
pids=()
for worker in "$@"; do
  mapfile -t running < <(jobs -rp || :)
  if ((${#running[@]} >= 8)); then wait -n || :; fi
  join "$worker" >"$tmp/$worker.out" 2>"$tmp/$worker.err" &
  pids+=("$!")
done
failed=0
i=0
for worker in "$@"; do
  if wait "${pids[i]}"; then
    printf '%s\t%s\n' "$worker" "$(<"$tmp/$worker.out")"
  else
    failed=1
    sed "s/^/$worker: /" "$tmp/$worker.err" >&2
  fi
  i=$((i + 1))
done
exit "$failed"
