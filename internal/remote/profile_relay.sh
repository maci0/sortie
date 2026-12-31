#!/usr/bin/env bash
# relay profile: forwards packets between the machines of a fleet that cannot reach each other
# directly. Runs until stopped. Run as ~/.sortie/<id>/profile without arguments. Needs a UDP port
# that the workers can reach.
#
# Env (from the session's env file, all optional):
#   RELAY_MODE       wg (default): this machine is the hub of a kernel WireGuard network and
#                    decrypts what it forwards. scripts/relay-join.sh adds workers.
#                    peer-relay: a Tailscale peer relay for machines already on your tailnet. It
#                    forwards their encrypted packets. Needs TS_AUTHKEY.
#   RELAY_PORT       UDP port, 40000 by default. Grok VMs got no answers from UDP 443.
#   RELAY_ENDPOINT   public IPv4 address of this machine. EC2 supplies it.
#   RELAY_SUBNET     wg: the network's /24, 10.77.0.0/24 by default
#   RELAY_MTU        wg: 1280 to 1440, 1420 by default
#   TS_AUTHKEY       peer-relay: Tailscale or Headscale auth key, never passed on argv
#   TS_LOGIN_SERVER  peer-relay: Headscale URL
#
# relay-join.sh runs `profile enroll NAME PUBLIC_KEY` over SSH. Keys and peers live in the session
# directory: `sortie restart` keeps them, `sortie rm` deletes them.
set +x
set -euo pipefail
shopt -s inherit_errexit

interface=sortie0
D=$PWD
if [[ ${BASH_SOURCE[0]} == */profile ]]; then D=${BASH_SOURCE[0]%/*}; fi # --workdir changes the cwd
state=$D/relay
umask 077

bad() { echo "relay profile: $*" >&2; exit 2; }
fail() { echo "relay profile: $*" >&2; exit 1; }
uid=$(id -u)
root=()
if [[ $uid -ne 0 ]]; then root=(sudo -n); fi
octet='(25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])'
ipv4="$octet\\.$octet\\.$octet\\.$octet"

# enroll gives NAME an address and prints what the worker needs. A known name keeps its address
# and gets the new key, so a replaced worker stays reachable where it was.
enroll() {
  local name=$1 key=$2 address='' taken=' ' peer_address peer_name peer_key subnet port mtu endpoint n
  local -a peers=() stale=()
  [[ $name =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$ ]] || bad 'bad worker name'
  [[ $key =~ ^[A-Za-z0-9+/]{43}=$ ]] || bad 'bad public key'
  [[ -s $state/ready ]] || fail 'the relay is not running'
  read -r subnet port mtu endpoint <"$state/ready"
  exec 9>>"$state/lock"
  flock 9
  while read -r peer_address peer_name peer_key; do
    if [[ $peer_name == "$name" || $peer_key == "$key" ]]; then
      address=${address:-$peer_address}
      [[ $peer_key == "$key" ]] || stale+=("$peer_key")
    else
      peers+=("$peer_address $peer_name $peer_key")
      taken+="$peer_address "
    fi
  done <"$state/peers"
  for ((n = 2; n < 255 && ${#address} == 0; n++)); do
    [[ $taken == *" ${subnet%.*}.$n "* ]] || address=${subnet%.*}.$n
  done
  [[ -n $address ]] || fail 'every address of the network is taken'
  peers+=("$address $name $key")
  printf '%s\n' "${peers[@]}" >"$state/peers.tmp"
  mv -f "$state/peers.tmp" "$state/peers"
  for peer_key in "${stale[@]}"; do "${root[@]}" wg set "$interface" peer "$peer_key" remove; done
  "${root[@]}" wg set "$interface" peer "$key" allowed-ips "$address/32"
  key=$(wg pubkey <"$state/key")
  echo "relay-peer $address $subnet $key $endpoint:$port $mtu"
}

if [[ ${1:-} == enroll && $# -eq 3 ]]; then
  enroll "$2" "$3"
  exit
fi

mode=${RELAY_MODE:-wg}
port=${RELAY_PORT:-40000}
endpoint=${RELAY_ENDPOINT:-}
subnet=${RELAY_SUBNET:-10.77.0.0/24}
mtu=${RELAY_MTU:-1420}
if (($#)); then
  bad 'no arguments expected; use the env file'
fi
[[ $mode == wg || $mode == peer-relay ]] || bad 'RELAY_MODE must be wg or peer-relay'
if [[ ! $port =~ ^[1-9][0-9]{0,4}$ ]] || ((port < 1024 || port > 65535)); then bad 'RELAY_PORT must be 1024 to 65535'; fi
[[ -z $endpoint || $endpoint =~ ^$ipv4$ ]] || bad 'RELAY_ENDPOINT must be an IPv4 address'
[[ $subnet =~ ^$ipv4/24$ && $subnet == *.0/24 ]] || bad 'RELAY_SUBNET must be a /24, such as 10.77.0.0/24'
if [[ ! $mtu =~ ^[1-9][0-9]{3}$ ]] || ((mtu < 1280 || mtu > 1440)); then bad 'RELAY_MTU must be 1280 to 1440'; fi
if [[ $mode == peer-relay ]]; then
  [[ -n ${TS_AUTHKEY:-} ]] || bad 'peer-relay needs TS_AUTHKEY in the env file'
  if [[ -n ${TS_LOGIN_SERVER:-} && ! $TS_LOGIN_SERVER =~ ^https?://[A-Za-z0-9.:/_-]+$ ]]; then bad 'TS_LOGIN_SERVER must be a URL'; fi
fi

for t in curl flock; do
  command -v "$t" >/dev/null || fail "missing on this machine: $t"
done
if [[ -z $endpoint ]]; then
  metadata=http://169.254.169.254/latest
  if token=$(curl -fsS --noproxy '*' --max-time 3 -X PUT -H 'X-aws-ec2-metadata-token-ttl-seconds: 60' "$metadata/api/token" 2>/dev/null); then
    endpoint=$(curl -fsS --noproxy '*' --max-time 3 -H "X-aws-ec2-metadata-token: $token" "$metadata/meta-data/public-ipv4" 2>/dev/null) || endpoint=
  fi
  [[ $endpoint =~ ^$ipv4$ ]] || fail "could not find this machine's public address; set RELAY_ENDPOINT in the env file"
fi
mkdir -p "$state"
rm -f "$state/ready"

if [[ $mode == peer-relay ]]; then
  # From https://pkgs.tailscale.com/stable/tailscale_VERSION_ARCH.tgz.sha256
  TAILSCALE_VERSION=1.106.6
  machine=$(uname -sm)
  case $machine in
    'Linux x86_64') arch=amd64 sum=c5913f5e0ffe507759df6bdc318c6668b808dd798dd48ccdb085403c3b702eb7 ;;
    'Linux aarch64') arch=arm64 sum=76acc25127c51ea02241030e996e986144d8b9e1097140bba84bd37853ed0c28 ;;
    *) fail "this machine is $machine; peer-relay needs Linux on x86_64 or aarch64" ;;
  esac
  printf '%s' "$TS_AUTHKEY" >"$state/authkey"
  unset TS_AUTHKEY
  bin=$state/tailscale_${TAILSCALE_VERSION}_$arch
  if [[ ! -x $bin/tailscaled ]]; then
    curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 30 --speed-limit 1024 --speed-time 60 \
      -o "$state/tailscale.tgz" "https://pkgs.tailscale.com/stable/${bin##*/}.tgz"
    echo "$sum  $state/tailscale.tgz" | sha256sum -c - >/dev/null
    tar -xzf "$state/tailscale.tgz" -C "$state"
    rm -f "$state/tailscale.tgz"
  fi
  # Forwarding for others needs no interface here: this machine's own routes stay as they are.
  "$bin/tailscaled" --tun=userspace-networking --port=0 --statedir="$state" --socket="$state/tailscaled.sock" &
  pid=$!
  trap 'trap "" HUP INT TERM; kill -TERM "$pid" 2>/dev/null || :; wait "$pid" 2>/dev/null || :; rm -f "$state/authkey"' EXIT
  trap 'exit 143' HUP INT TERM
  tailscale() { "$bin/tailscale" --socket="$state/tailscaled.sock" "$@"; }
  for _ in {1..50}; do
    [[ ! -S $state/tailscaled.sock ]] || break
    sleep 0.2
  done
  login=()
  if [[ -n ${TS_LOGIN_SERVER:-} ]]; then login=(--login-server="$TS_LOGIN_SERVER"); fi
  tailscale up --auth-key="file:$state/authkey" --hostname="sortie-relay-${D##*/}" --accept-dns=false --accept-routes=false --timeout=60s "${login[@]}"
  rm -f "$state/authkey"
  tailscale set --relay-server-port="$port" --relay-server-static-endpoints="$endpoint:$port"
  echo "relay: Tailscale peer relay ready on $endpoint UDP $port"
  wait "$pid"
  exit
fi

# apt waits only for dpkg's lock, and only if told to. A machine that is updating itself holds the others too.
apt_get() {
  local end=$((SECONDS + 300)) log rc
  log=$(mktemp)
  while :; do
    rc=0
    "${root[@]}" env DEBIAN_FRONTEND=noninteractive LC_ALL=C apt-get -o DPkg::Lock::Timeout=60 "$@" </dev/null 2>"$log" || rc=$?
    if [[ $rc -eq 0 || $SECONDS -ge $end || $(<"$log") != *"Could not get lock"* ]]; then break; fi
    echo 'waiting for another apt to finish' >&2
    sleep 5
  done
  [[ ! -s $log ]] || printf '%s\n' "$(<"$log")" >&2
  rm -f "$log"
  return "$rc"
}
missing=()
command -v wg >/dev/null || missing+=(wireguard-tools)
command -v nft >/dev/null || missing+=(nftables)
command -v ip >/dev/null || missing+=(iproute2)
if ((${#missing[@]})); then
  command -v apt-get >/dev/null || fail "missing on this machine: ${missing[*]}"
  echo "relay: installing ${missing[*]}"
  apt_get -qq update
  apt_get -qq install -y "${missing[@]}" >/dev/null
fi

# The interface's alias names its session: a leftover of this one is replaced, another relay's is not.
alias_file=/sys/class/net/$interface/ifalias
if ip link show "$interface" >/dev/null 2>&1; then
  owner=$(cat "$alias_file" 2>/dev/null) || owner=
  [[ $owner == "sortie-relay:$D" ]] || fail "$interface already exists on this machine"
  "${root[@]}" ip link delete "$interface"
fi
cleanup() {
  trap '' HUP INT TERM
  rm -f "$state/ready"
  "${root[@]}" ip link delete "$interface" 2>/dev/null || :
  "${root[@]}" nft delete table ip sortie_relay 2>/dev/null || :
}
trap cleanup EXIT
trap 'exit 143' HUP INT TERM

if [[ ! -s $state/key ]]; then
  wg genkey >"$state/key.tmp"
  mv -f "$state/key.tmp" "$state/key"
fi
touch "$state/peers"
# Workers reach each other through the tunnel and nothing else: not this machine's services, not
# its other networks. No rule tracks connections, which would cost CPU on every forwarded packet.
"${root[@]}" nft -f - <<RULES
table ip sortie_relay
delete table ip sortie_relay
table ip sortie_relay {
  chain forward {
    type filter hook forward priority 0; policy accept;
    iifname "$interface" oifname "$interface" accept
    iifname "$interface" drop
    oifname "$interface" drop
  }
  chain input {
    type filter hook input priority 0; policy accept;
    iifname "$interface" icmp type { echo-request, echo-reply } accept
    iifname "$interface" drop
  }
  chain output {
    type filter hook output priority 0; policy accept;
    oifname "$interface" icmp type redirect drop
  }
}
RULES
"${root[@]}" ip link add "$interface" type wireguard || fail 'this kernel has no WireGuard'
"${root[@]}" ip link set "$interface" alias "sortie-relay:$D"
"${root[@]}" wg set "$interface" listen-port "$port" private-key "$state/key"
while read -r address _ key; do
  "${root[@]}" wg set "$interface" peer "$key" allowed-ips "$address/32"
done <"$state/peers"
"${root[@]}" ip address add "${subnet%.*}.1/24" dev "$interface"
"${root[@]}" ip link set "$interface" mtu "$mtu" up
# Forwarding only for packets that arrive through the tunnel; the machine-wide switch stays as it is.
"${root[@]}" sysctl -qw "net.ipv4.conf.$interface.forwarding=1"
echo "$subnet $port $mtu $endpoint" >"$state/ready.tmp"
mv -f "$state/ready.tmp" "$state/ready"
echo "relay: WireGuard hub ready on $endpoint UDP $port, network $subnet, MTU $mtu"
echo 'relay: add workers from the launcher with scripts/relay-join.sh RELAY WORKER...'
sleep infinity &
wait "$!"
