#!/usr/bin/env bash
# Opt-in live smoke test against a single disposable Grok VM exercising:
#   - local SSH mux (SORTIE_MUX)
#   - zero-token Grok --no-hold launch
#   - opt-in resident sortie-agent daemon (SORTIE_AGENT + SORTIE_AGENT_DAEMON=1)
#   - keepalive --no-turn
# Requires ~/.grok/auth.json and an unencrypted SSH private key (SORTIE_SSH_KEY
# or ~/.ssh/id_ed25519). Always removes the disposable VM and stops the mux.
set -euo pipefail
cd "$(dirname -- "${BASH_SOURCE[0]}")/../.."

grok_auth="${HOME}/.grok/auth.json"
ssh_key="${SORTIE_SSH_KEY:-${HOME}/.ssh/id_ed25519}"
if [[ ! -r "${grok_auth}" ]]; then
  echo "missing Grok login: ${grok_auth}" >&2
  exit 1
fi
if [[ ! -r "${ssh_key}" ]]; then
  echo "missing SSH private key: ${ssh_key}" >&2
  exit 1
fi

make build
make build-agent GOOS=linux GOARCH=amd64
agent_bin="${PWD}/.scratch/sortie-agent_linux_amd64"
cp -f "${PWD}/.scratch/sortie-agent" "${agent_bin}"
sortie_bin="${PWD}/.scratch/sortie"

work="$(mktemp -d)"
sock_dir="$(mktemp -d /tmp/sortie-grok-smoke-XXXXXX)"
export XDG_STATE_HOME="${work}/state"
export SORTIE_MUX="${sock_dir}/mux.sock"
export SORTIE_SSH_KEY="${ssh_key}"
session_id=""

cleanup() {
  if [[ -n "${session_id}" ]]; then
    SORTIE_AGENT="${agent_bin}" "${sortie_bin}" agent stop --force "${session_id}" >/dev/null 2>&1 || true
    "${sortie_bin}" rm --force "${session_id}" >/dev/null 2>&1 || true
  fi
  "${sortie_bin}" mux stop >/dev/null 2>&1 || true
  rm -rf -- "${work}" "${sock_dir}"
}
trap cleanup EXIT

"${sortie_bin}" mux start --idle=2m
session_id="$("${sortie_bin}" run --backend=grok --no-hold -d shell)"
echo "launched ${session_id}"

"${sortie_bin}" inspect "${session_id}"
"${sortie_bin}" stats --no-stream "${session_id}"
"${sortie_bin}" exec "${session_id}" -- uname -a
"${sortie_bin}" mux status

sync_src="${work}/sync-src"
mkdir -p "${sync_src}"
printf 'smoke\n' > "${sync_src}/hello.txt"

SORTIE_AGENT="${agent_bin}" SORTIE_AGENT_DAEMON=1 "${sortie_bin}" inspect "${session_id}"
SORTIE_AGENT="${agent_bin}" SORTIE_AGENT_DAEMON=1 "${sortie_bin}" stats --no-stream "${session_id}"
# shellcheck disable=SC2088 # remote path expanded on the VM by sortie sync
SORTIE_AGENT="${agent_bin}" SORTIE_AGENT_DAEMON=1 "${sortie_bin}" sync "${session_id}" "${sync_src}" '~/smoke-sync'
SORTIE_AGENT="${agent_bin}" "${sortie_bin}" agent status "${session_id}"
SORTIE_AGENT="${agent_bin}" "${sortie_bin}" agent metrics --limit=5 "${session_id}"
SORTIE_AGENT="${agent_bin}" "${sortie_bin}" agent events --limit=10 "${session_id}"
SORTIE_AGENT="${agent_bin}" "${sortie_bin}" agent stop --force "${session_id}"

timeout 10s "${sortie_bin}" keepalive --no-turn "${session_id}" || true
echo "smoke test completed for ${session_id}"
