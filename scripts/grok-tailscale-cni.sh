#!/usr/bin/env bash
set -euo pipefail

if (($# != 4)) || [[ $1 != k0s ]]; then
  echo 'usage: grok-tailscale-cni.sh k0s POD_CIDR TAILSCALE_BINARY SOCKET' >&2
  exit 2
fi

cluster=10.244.0.0/16
cidr=$2
if [[ ! $cidr =~ ^10\.244\.([0-9]{1,3})\.0/24$ ]] ||
  ((10#${BASH_REMATCH[1]} > 255)); then
  echo 'expected a /24 allocated from 10.244.0.0/16' >&2
  exit 2
fi
gateway=${cidr%.*}.1
# Tools before any side effect: a missing tailscale binary would otherwise
# install the bridge, firewall rules and conflist, then die without advertising
# the pod route.
for t in "$3" jq ip iptables install; do
  command -v "$t" >/dev/null 2>&1 || { echo "missing on this host: $t" >&2; exit 1; }
done
bridge=sortiecni0
cni_name=sortie-tailscale
cni_path=/etc/cni/net.d/10-sortie-tailscale.conflist

# Reuse the installed bridge and filename on an enrolled worker. A second
# conflist could change which bridge new pods use while old pods are running.
shopt -s nullglob
existing=(/etc/cni/net.d/10-*-tailscale.conflist)
case ${#existing[@]} in
  0) ;;
  1)
    cni_path=${existing[0]}
    bridge=$(jq -er --arg cidr "$cidr" '
      .plugins[0] | select(.type == "bridge" and .ipam.ranges[0][0].subnet == $cidr)
      | .bridge | select(test("^[a-zA-Z0-9_-]{1,15}$"))' "$cni_path")
    cni_name=$(jq -er '.name | select(test("^[a-zA-Z0-9_-]+$"))' "$cni_path")
    ;;
  *)
    echo 'found multiple Tailscale CNI configs' >&2
    exit 1
    ;;
esac
addrs=$(ip -4 -o addr show | awk '$4 ~ /^100[.]103[.]44[.]/ {print $2}')
tailnet_interfaces=()
if [[ -n $addrs ]]; then
  mapfile -t tailnet_interfaces <<< "$addrs"
fi
if ((${#tailnet_interfaces[@]} != 1)); then
  echo 'expected one interface with an address in 100.103.44.0/24' >&2
  exit 1
fi
tailnet=${tailnet_interfaces[0]}
wan=$(ip -4 route show default | awk 'NR == 1 {for (i = 1; i < NF; i++) if ($i == "dev") {print $(i + 1); exit}}')
test -n "$wan"
ip link show "$wan" >/dev/null
ip link show "$tailnet" >/dev/null
sysctl -qw net.ipv4.ip_forward=1

rule() {
  local binary=$1 table=$2 chain=$3
  shift 3
  "$binary" -w -t "$table" -C "$chain" "$@" 2>/dev/null ||
    "$binary" -w -t "$table" -I "$chain" 1 "$@"
}

forwarding_rules() {
  local binary=$1
  rule "$binary" filter FORWARD -i "$bridge" -o "$bridge" -s "$cidr" -d "$cidr" -j ACCEPT
  rule "$binary" filter FORWARD -i "$bridge" -o "$tailnet" -s "$cidr" -j ACCEPT
  rule "$binary" filter FORWARD -i "$tailnet" -o "$bridge" -d "$cidr" -j ACCEPT
  rule "$binary" filter FORWARD -i "$tailnet" -o "$tailnet" -s 100.103.44.0/24 -d "$cluster" -m conntrack --ctstate DNAT -j ACCEPT
  rule "$binary" filter FORWARD -i "$tailnet" -o "$tailnet" -s "$cluster" -d 100.103.44.0/24 -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
  rule "$binary" filter FORWARD -i "$bridge" -o "$wan" -s "$cidr" -j ACCEPT
  rule "$binary" filter FORWARD -i "$wan" -o "$bridge" -d "$cidr" -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
}

forwarding_rules iptables
# The VM's Docker firewall can also drop forwarding in legacy iptables.
if iptables-legacy -S FORWARD 2>/dev/null | grep '^-P FORWARD DROP' >/dev/null; then
  forwarding_rules iptables-legacy
fi
rule iptables nat POSTROUTING -s "$cidr" ! -d "$cluster" -o "$wan" -j MASQUERADE

install -d /etc/cni/net.d
config=$(mktemp /etc/cni/net.d/.sortie-tailscale.XXXXXXXX)
trap 'test ! -e "$config" || unlink "$config"' EXIT
cat > "$config" <<EOF
{
  "cniVersion": "1.0.0",
  "name": "$cni_name",
  "plugins": [
    {"type": "bridge", "bridge": "$bridge", "isGateway": true, "mtu": 1280,
     "ipam": {"type": "host-local", "ranges": [[{"subnet": "$cidr", "gateway": "$gateway"}]],
              "routes": [{"dst": "0.0.0.0/0"}]}},
    {"type": "portmap", "capabilities": {"portMappings": true}}
  ]
}
EOF
chmod 644 "$config"
mv -f -- "$config" "$cni_path"
"$3" --socket="$4" set --advertise-routes="$cidr"
