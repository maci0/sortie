#!/usr/bin/env bash
# Runs on a machine that joins a relay, sent on standard input. The private key stays on it.
#   relay_worker.sh key                                    prints "relay-key PUBLIC_KEY"
#   relay_worker.sh join ADDRESS SUBNET HUB_KEY ENDPOINT MTU   connects and waits for an answer
set -euo pipefail
shopt -s inherit_errexit
interface=sortie0 dir=/run/sortie-relay
uid=$(id -u)
root=()
if [[ $uid -ne 0 ]]; then root=(sudo -n); fi
install_packages() {
  command -v apt-get >/dev/null || { echo "missing on this machine: $*" >&2; exit 1; }
  local options=(-qq -o DPkg::Lock::Timeout=120)
  "${root[@]}" env DEBIAN_FRONTEND=noninteractive apt-get "${options[@]}" update </dev/null >&2
  "${root[@]}" env DEBIAN_FRONTEND=noninteractive apt-get "${options[@]}" install -y "$@" </dev/null >&2
}
owner=$(cat "/sys/class/net/$interface/ifalias" 2>/dev/null) || owner=
if [[ $owner == sortie-relay:* ]]; then
  echo 'this machine is the relay' >&2
  exit 1
fi
case $1 in
  key)
    missing=()
    command -v wg >/dev/null || missing+=(wireguard-tools)
    command -v ip >/dev/null || missing+=(iproute2)
    if ((${#missing[@]})); then install_packages "${missing[@]}"; fi
    "${root[@]}" install -d -m 700 "$dir"
    # shellcheck disable=SC2016 # expanded by the root shell
    "${root[@]}" sh -c 'umask 077; cd "$1" && { [ -s key ] || { wg genkey >key.tmp && mv -f key.tmp key; }; } && echo "relay-key $(wg pubkey <key)"' sh "$dir"
    ;;
  join)
    address=$2 subnet=$3 hub=$4 endpoint=$5 mtu=$6
    routes=$(ip -4 route show "$subnet")
    if [[ -n $routes && $routes != *"dev $interface "* ]]; then
      echo "$subnet is already routed on this machine; set RELAY_SUBNET on the relay" >&2
      exit 1
    fi
    if ! ip link show "$interface" >/dev/null 2>&1 && ! "${root[@]}" ip link add "$interface" type wireguard 2>/dev/null; then
      command -v wireguard-go >/dev/null || install_packages wireguard-go
      "${root[@]}" wireguard-go "$interface" >&2
    fi
    peers=$("${root[@]}" wg show "$interface" peers)
    for peer in $peers; do
      if [[ $peer != "$hub" ]]; then "${root[@]}" wg set "$interface" peer "$peer" remove; fi
    done
    # Keepalive opens the path through NAT and holds it: Grok's drops idle mappings after about two minutes.
    "${root[@]}" wg set "$interface" private-key "$dir/key" peer "$hub" endpoint "$endpoint" allowed-ips "$subnet" persistent-keepalive 25
    current=$(ip -4 -o address show dev "$interface")
    if [[ $current != *" $address/24 "* ]]; then
      "${root[@]}" ip -4 address flush dev "$interface"
      "${root[@]}" ip address add "$address/24" dev "$interface"
    fi
    "${root[@]}" ip link set "$interface" mtu "$mtu" up
    for _ in {1..40}; do
      seen=$("${root[@]}" wg show "$interface" latest-handshakes)
      if [[ $seen =~ [[:space:]][1-9][0-9]*$ ]]; then exit 0; fi
      sleep 0.5
    done
    echo "no answer from the relay at $endpoint (UDP)" >&2
    exit 1
    ;;
  *) exit 2 ;;
esac
