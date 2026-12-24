#!/usr/bin/env bash
# nomad launch profile: runs a HashiCorp Nomad client that joins existing servers.
# Run as `bash profile_nomad.sh [ARGS...]` with cwd = the session dir ~/.sortie/<id>; ARGS are
# appended to `nomad agent`. Runs as the login user with passwordless `sudo -n`, or as root;
# the client itself runs as root, which most task drivers need.
#
# Optional TLS uses a worker certificate and verifies the server region and role.
# The HTTP API always binds to loopback. The session env supplies NOMAD_SERVERS
# and can set NOMAD_DATACENTER, NOMAD_NODE_CLASS, NOMAD_NETWORK_INTERFACE or NODE_NAME.
set +x
set -euo pipefail

# NOMAD_SHA256 is the linux_amd64 line of
# https://releases.hashicorp.com/nomad/2.1.1/nomad_2.1.1_SHA256SUMS, whose .sig verified
# against HashiCorp's key C874 011F 0AB4 0511 0D02 1055 3436 5D94 72D7 468F
# (https://www.hashicorp.com/.well-known/pgp-key.txt).
NOMAD_VERSION=2.1.1
NOMAD_SHA256=073084f7690fdaea756ff1eff8b669b25c3a6c17778f19ae0c47606973ed3f39
NOMAD_ZIP_URL="https://releases.hashicorp.com/nomad/$NOMAD_VERSION/nomad_${NOMAD_VERSION}_linux_amd64.zip"

if [ -z "${NOMAD_SERVERS:-}" ]; then
  echo "nomad profile: set NOMAD_SERVERS in the env file" >&2
  exit 2
fi
# Values are spliced into HCL strings: allow only characters an address or name needs, so
# none can close the string or start an ${...} interpolation.
check() {
  case $2 in
    *[!$3]*) echo "nomad profile: $1 has a character outside [$3]" >&2; exit 2 ;;
    *) ;;
  esac
}
check NOMAD_SERVERS "$NOMAD_SERVERS" '0-9A-Za-z.:,_-'
check NOMAD_DATACENTER "${NOMAD_DATACENTER:-}" '0-9A-Za-z._-'
check NOMAD_NODE_CLASS "${NOMAD_NODE_CLASS:-}" '0-9A-Za-z._-'
check NOMAD_NETWORK_INTERFACE "${NOMAD_NETWORK_INTERFACE:-}" '0-9A-Za-z._-'
check NODE_NAME "${NODE_NAME:-}" '0-9A-Za-z._-'
servers=
IFS=, read -ra list <<<"$NOMAD_SERVERS"
for s in "${list[@]}"; do [ -z "$s" ] || servers+="${servers:+, }\"$s\""; done
if [ -z "$servers" ]; then
  echo "nomad profile: set NOMAD_SERVERS in the env file" >&2
  exit 2
fi

secure=0
if [ -n "${NOMAD_CA_B64:-}${NOMAD_CERT_B64:-}${NOMAD_KEY_B64:-}" ]; then
  if [ -z "${NOMAD_CA_B64:-}" ] || [ -z "${NOMAD_CERT_B64:-}" ] || [ -z "${NOMAD_KEY_B64:-}" ]; then
    echo "nomad profile: set all of NOMAD_CA_B64, NOMAD_CERT_B64 and NOMAD_KEY_B64" >&2
    exit 2
  fi
  if [ "$#" -ne 0 ]; then
    echo "nomad profile: agent arguments are unavailable with worker TLS" >&2
    exit 2
  fi
  secure=1
  for s in "${list[@]}"; do
    [ -n "$s" ] || continue
    if [[ ! $s =~ ^(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2}):([1-9][0-9]{0,4})$ ]]; then
      echo "nomad profile: TLS requires private IPv4 RPC endpoints" >&2
      exit 2
    fi
    a=$((10#${BASH_REMATCH[1]})) b=$((10#${BASH_REMATCH[2]}))
    c=$((10#${BASH_REMATCH[3]})) d=$((10#${BASH_REMATCH[4]}))
    port=$((10#${BASH_REMATCH[5]}))
    if ! (( b <= 255 && c <= 255 && d <= 255 && port > 0 && port <= 65535 &&
      (a == 10 || a == 127 || (a == 172 && b >= 16 && b <= 31) ||
       (a == 192 && b == 168) || (a == 100 && b >= 64 && b <= 127)) )); then
      echo "nomad profile: TLS requires private IPv4 RPC endpoints" >&2
      exit 2
    fi
  done
fi
case ${NOMAD_ACL:-0} in
  0|1) ;;
  *) echo "nomad profile: NOMAD_ACL must be 0 or 1" >&2; exit 2 ;;
esac
if [[ (${NOMAD_ACL:-0} == 1 || -n ${NOMAD_WORKER_TOKEN:-}) && $secure == 0 ]]; then
  echo "nomad profile: ACL settings require worker TLS" >&2
  exit 2
fi

host_platform=$(uname -sm)
case "$host_platform" in
  "Linux x86_64") ;;
  *) echo "nomad profile: this machine is $host_platform; only Linux x86_64 is supported" >&2; exit 1 ;;
esac
for t in curl sha256sum; do
  command -v "$t" >/dev/null || { echo "nomad profile: missing on this machine: $t" >&2; exit 1; }
done

uid=$(id -u)
as_root() { if [ "$uid" -eq 0 ]; then "$@"; else sudo -n "$@"; fi; }
root=()
if [ "$uid" -ne 0 ]; then root=(sudo -n); fi
# apt waits only for dpkg's lock, and only if told to. A machine that is updating itself holds the others too.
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

D=$PWD
if [[ ${BASH_SOURCE[0]} == */profile ]]; then D=${BASH_SOURCE[0]%/*}; fi
[[ ${D##*/} =~ ^[a-zA-Z0-9_-]+$ ]] || exit 2
umask 077
if (( secure )); then
  tls_dir=$D/nomad-tls
  check session_path "$tls_dir" '0-9A-Za-z./_-'
  staging=$(mktemp -d "$D/.nomad-tls-XXXXXX")
  trap 'rm -rf "$staging"' EXIT
  decode() {
    if ! printf '%s' "$2" | base64 -d >"$staging/$1" || [ ! -s "$staging/$1" ]; then
      echo "nomad profile: invalid base64 TLS material" >&2
      exit 2
    fi
  }
  decode ca.pem "$NOMAD_CA_B64"
  decode cert.pem "$NOMAD_CERT_B64"
  decode key.pem "$NOMAD_KEY_B64"
  if [ -n "${NOMAD_WORKER_TOKEN:-}" ]; then
    printf '%s' "$NOMAD_WORKER_TOKEN" >"$staging/token"
  fi
  unset NOMAD_CA_B64 NOMAD_CERT_B64 NOMAD_KEY_B64 NOMAD_WORKER_TOKEN
  mkdir -p "$tls_dir"
  chmod 700 "$tls_dir"
  mv -f "$staging/"*.pem "$tls_dir/"
  if [ -f "$staging/token" ]; then
    mv -f "$staging/token" "$tls_dir/token"
  else
    rm -f "$tls_dir/token"
  fi
  rmdir "$staging"
  trap - EXIT
fi
dir=$HOME/.sortie/nomad/$NOMAD_VERSION
if [ ! -x "$dir/nomad" ]; then
  if ! command -v unzip >/dev/null; then
    echo "nomad profile: unzip is missing; installing it with apt-get"
    # needrestart's question about services, asked on the pane's terminal, would hold the launch.
    apt_get -qq update
    apt_get -qq install -y unzip
  fi
  mkdir -p "$HOME/.sortie/nomad"
  # Per-process temp beside the destination; mv -T refuses a non-empty target, so the
  # first racing rerun wins and the others drop their copy.
  tmp=$(mktemp -d "$HOME/.sortie/nomad/.install-XXXXXX")
  trap 'rm -rf "$tmp"' EXIT
  curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 30 --speed-limit 1024 --speed-time 60 -o "$tmp/nomad.zip" "$NOMAD_ZIP_URL"
  echo "$NOMAD_SHA256  $tmp/nomad.zip" | sha256sum -c -
  unzip -q "$tmp/nomad.zip" nomad -d "$tmp"
  rm "$tmp/nomad.zip"
  chmod 755 "$tmp/nomad"
  mv -T "$tmp" "$dir" 2>/dev/null || [ -x "$dir/nomad" ] || { echo "nomad profile: failed to install nomad into $dir" >&2; exit 1; }
  rm -rf "$tmp"
  trap - EXIT
fi

# The agent always runs as root, so its state lives outside $HOME.
data_dir=/var/lib/sortie-nomad/${D##*/}
{
  echo "data_dir = \"$data_dir\""
  echo "leave_on_terminate = true"
  echo "leave_on_interrupt = true"
  [ -z "${NOMAD_DATACENTER:-}" ] || echo "datacenter = \"$NOMAD_DATACENTER\""
  [ -z "${NODE_NAME:-}" ] || echo "name = \"$NODE_NAME\""
  echo "client {"
  echo "  meta {"
  echo "    sortie_session_id = \"${D##*/}\""
  echo "  }"
  echo "  enabled = true"
  echo "  servers = [$servers]"
  [ -z "${NOMAD_NODE_CLASS:-}" ] || echo "  node_class = \"$NOMAD_NODE_CLASS\""
  [ -z "${NOMAD_NETWORK_INTERFACE:-}" ] || echo "  network_interface = \"$NOMAD_NETWORK_INTERFACE\""
  echo "}"
  printf '%s\n' 'telemetry {
  prometheus_metrics = true
  publish_node_metrics = true
  publish_allocation_metrics = true
}'
  printf 'addresses {\n  http = "127.0.0.1"\n}\nadvertise {\n  http = "127.0.0.1"\n}\n'
  if (( secure )); then
    printf 'tls {\n  http = true\n  rpc = true\n  ca_file = "%s/ca.pem"\n  cert_file = "%s/cert.pem"\n  key_file = "%s/key.pem"\n  verify_server_hostname = true\n  verify_https_client = true\n}\n' "$tls_dir" "$tls_dir" "$tls_dir"
    if [[ ${NOMAD_ACL:-0} == 1 ]]; then printf 'acl {\n  enabled = true\n}\n'; fi
  fi
} >"$D/nomad-client.hcl.tmp"
mv -f "$D/nomad-client.hcl.tmp" "$D/nomad-client.hcl"
# The agent builds each exec task's root under its umask, and tasks run as nobody.
umask 022
as_root mkdir -p "$data_dir"
if (( ! secure )); then rm -rf "$D/nomad-tls"; fi

echo "nomad profile: starting nomad $NOMAD_VERSION client"
if [ "$uid" -eq 0 ]; then
  exec "$dir/nomad" agent -config="$D/nomad-client.hcl" "$@"
fi
exec sudo -n "$dir/nomad" agent -config="$D/nomad-client.hcl" "$@"
