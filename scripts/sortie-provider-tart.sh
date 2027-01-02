#!/usr/bin/env bash
# Sortie external provider for Apple Silicon macOS VMs via Tart (docs/backend/tart.md).
# Install on PATH as sortie-provider-tart. Needs bash 5, jq, ssh-keyscan, and tart (locally on
# macOS, or on a remote Mac reached via --provider-opt=host=ALIAS / SORTIE_TART_HOST).
#
#   provision        request JSON on stdin, handle and address JSON lines on stdout
#   status HANDLE    one JSON status line
#   release HANDLE   stop and delete the Tart VM; safe to repeat
#
# The handle is sortie-SESSION_ID (local) or HOST:sortie-SESSION_ID (remote Mac SSH alias).
set -euo pipefail
shopt -s inherit_errexit
umask 077

die() { echo "$*" >&2; exit 1; }
command -v jq >/dev/null || die 'missing on this host: jq'

host_pattern='[A-Za-z0-9._-]+'
session_pattern='[A-Za-z0-9_-]{1,64}'
vm_prefix='sortie-'

remote_host=''
vm_name=''
mac_cmd=()

set_mac_cmd() {
  if [[ -n $remote_host ]]; then
    mac_cmd=(ssh -o BatchMode=yes -o ConnectTimeout=10 -- "$remote_host")
  else
    mac_cmd=()
  fi
}

# run_tart_detached VM starts tart run in the background without holding stdout/stderr open.
run_tart_detached() {
  local name=$1
  if [[ -n $remote_host ]]; then
    local qname
    printf -v qname '%q' "$name"
    "${mac_cmd[@]}" "nohup tart run --no-graphics $qname >/dev/null 2>&1 </dev/null &"
  else
    nohup tart run --no-graphics "$name" >/dev/null 2>&1 </dev/null &
  fi
}

vm_state() {
  local out
  out=$("${mac_cmd[@]}" tart list --format json)
  jq -r --arg name "$1" '.[] | select(.Name == $name) | .State // empty' <<<"$out"
}

parse_handle() {
  if [[ $1 =~ ^(${host_pattern}):(${vm_prefix}${session_pattern})$ ]]; then
    remote_host=${BASH_REMATCH[1]}
    vm_name=${BASH_REMATCH[2]}
  elif [[ $1 =~ ^(${vm_prefix}${session_pattern})$ ]]; then
    remote_host=''
    vm_name=${BASH_REMATCH[1]}
  else
    die 'bad handle'
  fi
  set_mac_cmd
  if [[ -n $remote_host ]]; then
    command -v ssh >/dev/null || die 'missing on this host: ssh'
  else
    command -v tart >/dev/null || die 'missing on this host: tart'
  fi
}

option() {
  local value
  value=$(jq -r --arg name "$1" --arg default "$2" '.options[$name][0] // $default' <<<"$request")
  [[ $value =~ ^($3)$ ]] || die "bad --provider-opt=$1"
  printf '%s' "$value"
}

scan_host_key() {
  local ip=$1
  local key='' out i
  for ((i = 0; i < 30; i++)); do
    out=$("${mac_cmd[@]}" ssh-keyscan -T 3 -t ed25519 "$ip" 2>/dev/null || true)
    key=$(awk '$2 == "ssh-ed25519" {print $2 " " $3; exit}' <<<"$out")
    if [[ -n $key ]]; then
      printf '%s' "$key"
      return 0
    fi
    sleep 1
  done
}

provision() {
  request=$(cat)
  jq -e '.protocol == 1 and (.pubkey | type == "string" and test("^[a-z0-9@.-]+ [A-Za-z0-9+/=]+( [^\\n]*)?$"))
    and (.session_id | type == "string" and test("^[A-Za-z0-9_-]{1,64}$"))' <<<"$request" >/dev/null ||
    die 'unsupported request'

  local bad
  bad=$(jq -r '["image", "user", "host", "cpu", "memory", "disk", "ip-wait"] as $known
    | [(.options // {}) | to_entries[] | select((.key | IN($known[]) | not) or (.value | length != 1)) | .key] | first // empty' <<<"$request")
  [[ -z $bad ]] || die "unknown or repeated --provider-opt=$bad"

  local session image user cpu memory disk ip_wait handle state ip host_key
  session=$(jq -r .session_id <<<"$request")
  remote_host=$(option host "${SORTIE_TART_HOST:-}" "|$host_pattern")
  set_mac_cmd
  image=$(option image 'ghcr.io/cirruslabs/macos-sequoia-base:latest' '[A-Za-z0-9._/@:-]+')
  user=$(option user admin '[a-z_][a-z0-9_.-]{0,31}')
  cpu=$(option cpu '' '|[1-9][0-9]?')
  memory=$(option memory '' '|[1-9][0-9]{3,5}')
  disk=$(option disk '' '|[1-9][0-9]{1,3}')
  ip_wait=$(option ip-wait 90 '[1-9][0-9]{0,2}')
  ((ip_wait >= 5 && ip_wait <= 600)) || die '--provider-opt=ip-wait must be 5 to 600'
  if [[ -n $cpu ]]; then ((cpu >= 1 && cpu <= 64)) || die '--provider-opt=cpu must be 1 to 64'; fi
  if [[ -n $memory ]]; then ((memory >= 1024 && memory <= 262144)) || die '--provider-opt=memory must be 1024 to 262144'; fi
  if [[ -n $disk ]]; then ((disk >= 20 && disk <= 2000)) || die '--provider-opt=disk must be 20 to 2000'; fi

  vm_name="${vm_prefix}${session}"
  if [[ -n $remote_host ]]; then
    command -v ssh >/dev/null || die 'missing on this host: ssh'
    handle="${remote_host}:${vm_name}"
  else
    command -v tart >/dev/null || die 'missing on this host: tart'
    command -v ssh-keyscan >/dev/null || die 'missing on this host: ssh-keyscan'
    handle=$vm_name
  fi

  # Prove tart is reachable before reporting a handle so failed preflight does not leave an unreleasable record.
  "${mac_cmd[@]}" tart list --format json >/dev/null || die 'tart is not reachable on the Mac host'
  jq -cn --arg handle "$handle" '{handle: $handle}'

  state=$(vm_state "$vm_name")
  if [[ -z $state ]]; then
    "${mac_cmd[@]}" tart clone "$image" "$vm_name" >&2
    local set_args=()
    [[ -n $cpu ]] && set_args+=(--cpu "$cpu")
    [[ -n $memory ]] && set_args+=(--memory "$memory")
    [[ -n $disk ]] && set_args+=(--disk-size "$disk")
    if ((${#set_args[@]} > 0)); then
      "${mac_cmd[@]}" tart set "$vm_name" "${set_args[@]}" >&2
    fi
  fi

  if [[ $state != running ]]; then
    run_tart_detached "$vm_name"
  fi

  ip=$("${mac_cmd[@]}" tart ip --wait "$ip_wait" "$vm_name") || die "could not get IP for $vm_name"
  [[ $ip =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]] || die "unexpected IP from tart: $ip"

  host_key=$(scan_host_key "$ip")
  [[ -n $host_key ]] || die "SSH did not answer on $ip:22"
  jq -cn --arg handle "$handle" --arg addr "$ip:22" --arg user "$user" --arg host_key "$host_key" \
    '{handle: $handle, addr: $addr, user: $user, host_key: $host_key}'
}

status() {
  parse_handle "$1"
  local state
  state=$(vm_state "$vm_name")
  if [[ $state == running ]]; then
    echo '{"status":"running"}'
  else
    echo '{"status":"stopped"}'
  fi
}

release() {
  parse_handle "$1"
  local state
  state=$(vm_state "$vm_name")
  if [[ $state == running ]]; then
    "${mac_cmd[@]}" tart stop "$vm_name" >&2 || true
  fi
  state=$(vm_state "$vm_name")
  if [[ -n $state ]]; then
    "${mac_cmd[@]}" tart delete "$vm_name" >&2 || true
  fi
}

case ${1:-} in
  provision) (($# == 1)) || die 'usage: sortie-provider-tart provision'; provision ;;
  status) (($# == 2)) || die 'usage: sortie-provider-tart status HANDLE'; status "$2" ;;
  release) (($# == 2)) || die 'usage: sortie-provider-tart release HANDLE'; release "$2" ;;
  *) die 'usage: sortie-provider-tart {provision|status HANDLE|release HANDLE}' ;;
esac
